package api

// LLM 网关的额度预留与每用户在途请求闸（进程内）。
//
// 月度额度原来是「先 SUM(usage_logs) 与 limit 比较 → 放行 → 响应写完后才插入
// usage_logs」的 check-then-use：并发请求会读到同一个旧用量、全部通过检查，随后
// 各自记账，实际用量可以越过月度额度一个数量级（例如额度 10 万时并发 N 个
// max_tokens=32768 的请求能吃掉几十倍额度）。
//
// 准入分三步，任何一步都不在持锁时查库，也没有全进程共享的锁：
//
//  1. 登记（begin）：按账号 / 令牌 id 落到分片锁上，登记一个引用、记下该键「累计已释放
//     预留」的快照 releasedSnap；需要并发闸时在这里先占名额，超限直接 429、不查库。
//  2. 读用量：锁外查 MonthTokensByUser / TokenMonthUsage。
//  3. 判定与预留（commit）：回到同一分片锁，只做内存判定
//     used + reserved + (released - releasedSnap) + maxTokens <= limit，通过则记预留。
//
// 第 3 步里多加的 (released - releasedSnap) 用来收敛「锁外读用量」留下的竞态：
// handler 总是先把实际用量写进 usage_logs（recordUsage 同步执行），再在 defer 里释放
// 预留并把它累加进 released。所以对任何一条并发的已完成请求，要么它的释放发生在本次
// 快照之前——那它的记账也已提交，本次锁外读用量一定能看到；要么发生在快照之后——那它
// 的预留会出现在 released 的增量里。两者至少一个被计入，最坏只是保守地多算一次。
//
// 预留只在进程内，不写 usage_logs：月度余额展示（admin / me / MonthTokensByUser /
// TokenMonthUsage）仍然只统计真实用量。
//
// 并发闸只对设置了额度（账号 MonthlyTokenLimit 或令牌 Limit 非空）的请求生效，上限由
// Options.LLMMaxInflightPerUser（DSH_EE_LLM_MAX_INFLIGHT_PER_USER，默认 8，0 关闭）
// 控制；不限额的账号与令牌不经过这里的任何锁。
//
// 多实例部署的残余：预留与并发计数都是每实例一份（不落库），同一账号的并发请求落在
// 不同实例上时整体超额被收敛到「实例数 × 每实例在途上限 × 单请求 max_tokens」量级，
// 而不是完全消除。要做到跨实例严格，需要把预留行落库并在事务里校验，改动面更大。

import (
	"context"
	"fmt"
	"net/http"
	"sync"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// llmInflightShards 是分片锁的个数。不同账号 / 令牌大概率落在不同分片上，互不排队；
// 即便同一分片，持锁期间也只有几次 map 读写，没有 I/O。
const llmInflightShards = 64

// llmInflight 是进程内的在途计数与预留 token。零值可直接使用（map 在首次使用时创建）。
type llmInflight struct {
	shards [llmInflightShards]llmInflightShard
}

type llmInflightShard struct {
	mu    sync.Mutex
	users map[int64]*llmKeyState
	toks  map[int64]*llmKeyState
}

// llmKeyState 是一个账号或一把令牌的在途状态。
type llmKeyState struct {
	refs     int   // 正在准入或在途的请求数；归零即删条目，map 大小只与在途键数相关
	count    int   // 计入并发闸的在途请求数（只对账号键、且请求设了额度时累加）
	reserved int64 // 在途请求的 max_tokens 预留之和
	released int64 // 累计已释放的预留（单调递增），见文件头注释第 3 步
}

func (f *llmInflight) shard(id int64) *llmInflightShard {
	i := id % llmInflightShards
	if i < 0 {
		i = -i
	}
	return &f.shards[i]
}

func (sh *llmInflightShard) table(token bool) map[int64]*llmKeyState {
	if token {
		if sh.toks == nil {
			sh.toks = map[int64]*llmKeyState{}
		}
		return sh.toks
	}
	if sh.users == nil {
		sh.users = map[int64]*llmKeyState{}
	}
	return sh.users
}

// llmSlot 是一次请求在某个键（账号或令牌）上的登记。
type llmSlot struct {
	token    bool
	id       int64
	snap     int64 // begin 时的 released 快照
	counted  bool  // 是否占了并发闸名额
	reserved int64 // commit 后记下的预留
}

// begin 登记引用并取 released 快照；capN > 0 时先占并发名额，超限返回 false。
func (f *llmInflight) begin(token bool, id int64, capN int) (*llmSlot, bool) {
	sh := f.shard(id)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	t := sh.table(token)
	st := t[id]
	if capN > 0 && st != nil && st.count >= capN {
		return nil, false
	}
	if st == nil {
		st = &llmKeyState{}
		t[id] = st
	}
	st.refs++
	slot := &llmSlot{token: token, id: id, snap: st.released}
	if capN > 0 {
		st.count++
		slot.counted = true
	}
	return slot, true
}

// commit 在锁内只做内存判定并记预留；返回拒绝文案，空字符串表示已预留。
func (f *llmInflight) commit(slot *llmSlot, used, maxTokens, limit int64) string {
	sh := f.shard(slot.id)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	st := sh.table(slot.token)[slot.id]
	pending := st.reserved + (st.released - slot.snap)
	if msg := llmQuotaRejectMessage(used, pending, maxTokens, limit, slot.token); msg != "" {
		return msg
	}
	st.reserved += maxTokens
	slot.reserved = maxTokens
	return ""
}

// end 归还登记。settled=true 表示请求已经走完（实际用量已记账），预留计入 released；
// false 用于准入中途失败的回滚——这时不会有记账，不需要让别人保守多算。
func (f *llmInflight) end(slot *llmSlot, settled bool) {
	if slot == nil {
		return
	}
	sh := f.shard(slot.id)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	t := sh.table(slot.token)
	st := t[slot.id]
	if st == nil {
		return
	}
	st.reserved -= slot.reserved
	if settled {
		st.released += slot.reserved
	}
	if slot.counted {
		st.count--
	}
	st.refs--
	if st.refs <= 0 {
		delete(t, slot.id)
	}
}

// llmQuotaLease 是一次被放行请求占用的在途名额与预留 token。
// 调用方在请求收尾时 release（handler 里 defer）：所有返回路径（成功 / 失败 /
// 流式中断 / 客户端断开）都要覆盖，且必须在 recordUsage 之后。nil lease 表示请求
// 不受额度约束，release 是空操作。
type llmQuotaLease struct {
	inflight *llmInflight
	once     sync.Once
	slots    []*llmSlot
}

// release 归还在途名额与预留 token。重复调用安全；nil lease 安全。
func (l *llmQuotaLease) release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		for _, s := range l.slots {
			l.inflight.end(s, true)
		}
	})
}

// llmQuotaCheck 是一项额度判定：键（账号或令牌）、上限与锁外读用量的方法。
type llmQuotaCheck struct {
	token bool
	id    int64
	limit int64
	read  func(context.Context) (int64, error)
}

// llmReject 是准入失败时要写给客户端的错误。
type llmReject struct {
	status             int
	typ, code, message string
}

var llmInternalError = &llmReject{http.StatusInternalServerError, "server_error", "internal_error", "服务器内部错误"}

// acquire 依次完成 begin → 锁外读用量 → commit。capN > 0 时按账号 userID 占并发名额。
// 读用量失败返回 err（调用方记日志后回 500）；其余拒绝通过 llmReject 返回。
func (f *llmInflight) acquire(ctx context.Context, userID int64, capN int, checks []llmQuotaCheck, maxTokens int64) (*llmQuotaLease, *llmReject, error) {
	lease := &llmQuotaLease{inflight: f}
	rollback := func() {
		for _, s := range lease.slots {
			f.end(s, false)
		}
	}
	if capN > 0 {
		slot, ok := f.begin(false, userID, capN)
		if !ok {
			return nil, &llmReject{http.StatusTooManyRequests, "rate_limit_error", "rate_limit_exceeded",
				"当前并发请求过多，请稍后重试"}, nil
		}
		lease.slots = append(lease.slots, slot)
	}
	// 每项判定的键：账号键在上面已因并发闸登记过就复用，否则新登记（不占名额）。
	slots := make([]*llmSlot, len(checks))
	for i, c := range checks {
		if capN > 0 && !c.token && c.id == userID {
			slots[i] = lease.slots[0]
			continue
		}
		slot, _ := f.begin(c.token, c.id, 0)
		lease.slots = append(lease.slots, slot)
		slots[i] = slot
	}
	// 锁外读用量：不同账号、同一账号的并发请求都不在这里互相等待。
	used := make([]int64, len(checks))
	for i, c := range checks {
		n, err := c.read(ctx)
		if err != nil {
			rollback()
			return nil, llmInternalError, err
		}
		used[i] = n
	}
	for i, c := range checks {
		if msg := f.commit(slots[i], used[i], maxTokens, c.limit); msg != "" {
			rollback()
			return nil, &llmReject{http.StatusTooManyRequests, "insufficient_quota", "monthly_quota_exceeded", msg}, nil
		}
	}
	return lease, nil, nil
}

// reserveLLMQuota 是 LLM 额度准入的唯一入口。费用预算命中时直接拒绝；账号与令牌都不限额的
// 请求在预算检查通过后直接放行，不进任何锁、不受并发闸约束。
func (s *Server) reserveLLMQuota(r *http.Request, k *Principal, quota *store.UserQuota, maxTokens int64) (*llmQuotaLease, *llmReject) {
	// 组织级费用预算优先于账号 / 令牌额度：预算用完时所有账号和令牌都被拒绝。
	if rej := s.monthlyCostBudgetReject(r.Context()); rej != nil {
		return nil, rej
	}
	var checks []llmQuotaCheck
	if quota.MonthlyTokenLimit != nil {
		checks = append(checks, llmQuotaCheck{id: k.User.ID, limit: *quota.MonthlyTokenLimit,
			read: func(ctx context.Context) (int64, error) { return s.store.MonthTokensByUser(ctx, k.User.ID) }})
	}
	if k.Limit != nil {
		checks = append(checks, llmQuotaCheck{token: true, id: k.TokenID, limit: *k.Limit,
			read: func(ctx context.Context) (int64, error) { return s.store.TokenMonthUsage(ctx, k.TokenID) }})
	}
	if len(checks) == 0 {
		return nil, nil
	}
	lease, rej, err := s.llmInflight.acquire(r.Context(), k.User.ID, s.opts.LLMMaxInflightPerUser, checks, maxTokens)
	if err != nil {
		s.log.Error("llm quota usage", "user", k.User.ID, "token", k.TokenID, "err", err)
	}
	return lease, rej
}

// llmQuotaRejectMessage 返回额度拒绝文案；空字符串表示放行。
// 判定口径（账号与令牌一致）：used + reserved + maxTokens > limit 拒绝。
// 这里保留原来「已用完 / 没分配额度」的文案，只是把在途预留算进 used 一侧；
// 新增「剩余额度装不下本次 max_tokens」的文案，避免客户端以为额度已耗尽。
func llmQuotaRejectMessage(used, reserved, maxTokens, limit int64, perToken bool) string {
	tokenSuffix := ""
	if perToken {
		tokenSuffix = "（此令牌）"
	}
	switch {
	case limit == 0 && !perToken:
		return "管理员还没有给你分配额度，请联系管理员"
	case used+reserved >= limit:
		return "本月 token 额度已用完" + tokenSuffix + "，请联系管理员"
	case used+reserved+maxTokens > limit:
		return fmt.Sprintf("本次请求的 max_tokens（%d）超出本月剩余额度%s，请调小 max_tokens 或联系管理员",
			maxTokens, tokenSuffix)
	}
	return ""
}
