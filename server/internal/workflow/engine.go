package workflow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// Replay 决定「执行中崩溃、结果未知」的节点在接手时怎么办。
type Replay int

const (
	// ReplayRerun：没有外部副作用，直接重跑。
	ReplayRerun Replay = iota
	// ReplayAttach：用同一个 Task.Key 再调用一次 Execute，由执行器接上原来的任务。
	ReplayAttach
	// ReplayManual：不自动处理，等人判断。
	ReplayManual
)

// Task 是交给执行器的一次执行。
type Task struct {
	RunID   int64
	OwnerID int64
	NodeID  string
	Attempt int
	// Key 对同一次尝试固定不变，崩溃后接手时也相同；失败重试会换新的。
	Key string
	// Config 是引用已经替换好的节点配置。
	Config  json.RawMessage
	Timeout time.Duration
	// Resume 是人对这个节点的回应；第一次执行时为空。
	Resume json.RawMessage
	// Prompt 是上次停下来时给人看的内容，执行前用它核对人同意的和现在要做的是不是同一件事。
	Prompt json.RawMessage
	// Leaks 判断内容里有没有这次用到的密钥；没用密钥时为 nil。
	Leaks func(data []byte) bool
	// Context 是提交时的对话快照。
	Context *RunContext
	// Emit 把已经生成的文本片段推给正在看的人；不需要流式时为 nil。
	Emit func(text string)
	// Idle 在长时间等别的运行时调用，让出执行名额；返回的函数在等完后调用。
	// 不让出的话，互相等待的运行会把名额占满，谁也推不动。
	Idle func() (resume func())
}

// Suspend 让节点停下来等人处理。由执行器作为错误返回；人回应后节点带着 Task.Resume 重新执行。
type Suspend struct {
	Prompt    any
	Until     *time.Time
	Assignees []int64
}

func (Suspend) Error() string { return "等待人工处理" }

// TaskKey 是一次尝试的固定标识，用作外部任务的幂等键。
func TaskKey(runID int64, nodeID string, attempt int) string {
	if len(nodeID) > 64 { // 循环体里的节点名可能超过幂等键的长度上限
		nodeID = fmt.Sprintf("%x", sha256.Sum256([]byte(nodeID)))
	}
	return fmt.Sprintf("workflow:%d:%s:%d", runID, nodeID, attempt)
}

// Executor 执行一类节点，返回值必须能编码成 JSON 对象。
// 返回 Permanent 包装的错误表示重试没有意义。ctx 结束后应尽快返回，原因见 context.Cause。
type Executor interface {
	Replay() Replay
	Execute(ctx context.Context, task Task) (any, error)
}

var (
	// ErrAborted 是同一次运行里别的节点失败导致的取消；执行器应清理已经发起的外部任务。
	ErrAborted = errors.New("workflow run aborted")
	// ErrLost 表示这次运行已被取消或由其他实例接手，本实例不能再写入。
	ErrLost = errors.New("workflow run is no longer owned by this worker")
)

type permanentError struct{ error }

func (e permanentError) Unwrap() error { return e.error }

// Permanent 标记重试也不会成功的错误。
func Permanent(err error) error { return permanentError{err} }

func IsPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}

// Store 是引擎需要的持久化能力，由 *store.Store 实现。
type Store interface {
	ClaimWorkflowRun(ctx context.Context, ttl time.Duration) (*store.WorkflowRun, error)
	RenewWorkflowRun(ctx context.Context, r *store.WorkflowRun, ttl time.Duration) error
	ReleaseWorkflowRun(ctx context.Context, r *store.WorkflowRun) error
	WorkflowNodes(ctx context.Context, runID int64) ([]store.WorkflowNode, error)
	SaveWorkflowNode(ctx context.Context, r *store.WorkflowRun, n *store.WorkflowNode) error
	AppendWorkflowDelta(ctx context.Context, runID int64, nodeID string, attempt, seq int, text string) error
	FinishWorkflowRun(ctx context.Context, r *store.WorkflowRun, status string, outputs json.RawMessage, message string) error
}

const (
	maxRuns     = 32 // 每个实例同时推进的运行数
	maxParallel = 4  // 每次运行同时执行的节点数
	// crashBudget：在 retry 之外，最多容忍几次「执行中崩溃」。
	crashBudget   = 3
	maxErrorRunes = 2000
	persistTries  = 5
)

// Engine 领取并推进运行。字段在 Work 之前设好，之后不要改。
type Engine struct {
	Store     Store
	Executors map[string]Executor
	Log       *slog.Logger
	// LeaseTTL 是被强杀后其他实例最多要等多久；RenewEvery 也是发现「已取消」的延迟。
	LeaseTTL   time.Duration
	RenewEvery time.Duration
	PollEvery  time.Duration
	// Backoff 是第 n 次失败后的等待时间。
	Backoff func(attempt int) time.Duration
	// Secrets 取出流程保存的密钥。只在节点执行的那一刻读，不进数据库里的节点输入。
	Secrets func(ctx context.Context, workflowID int64) (map[string]string, error)
	kick    chan struct{}
	busy    atomic.Int64
}

// Kick 提醒本实例马上去领新的运行，不用等下一次轮询。
func (e *Engine) Kick() {
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

// New 用默认时间参数创建引擎。executors 只需要给出 llm / code / agent 这类外部节点。
func New(st Store, executors map[string]Executor, log *slog.Logger) *Engine {
	all := map[string]Executor{TypeStart: startNode{}, TypeIf: ifNode{}, TypeEnd: endNode{},
		TypeSwitch: pureNode(runSwitch), TypeTemplate: pureNode(runTemplate), TypeAggregate: pureNode(runAggregate), TypeList: pureNode(runList),
		TypeHuman: humanNode{}, TypeAnswer: pureNode(runAnswer), TypeAssign: pureNode(runAssign)}
	for typ, ex := range executors {
		all[typ] = ex
	}
	return &Engine{
		Store: st, Executors: all, Log: log,
		kick:     make(chan struct{}, 1),
		LeaseTTL: 30 * time.Second, RenewEvery: 2 * time.Second, PollEvery: time.Second,
		Backoff: func(attempt int) time.Duration { return min(time.Second<<min(attempt, 5), 30*time.Second) },
	}
}

func (e *Engine) idle() func() {
	e.busy.Add(-1)
	e.Kick()
	return func() { e.busy.Add(1) }
}

// Work 持续领取运行，直到 ctx 结束；返回前等手上的运行停稳并让出租约。
func (e *Engine) Work(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for ctx.Err() == nil {
		if e.busy.Load() < maxRuns {
			run, err := e.Store.ClaimWorkflowRun(ctx, e.LeaseTTL)
			if err == nil {
				wg.Add(1)
				e.busy.Add(1)
				go func() {
					defer wg.Done()
					defer e.Kick() // 名额空出来了，可能还有排队的
					defer e.busy.Add(-1)
					e.advance(ctx, run)
				}()
				continue
			}
			if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
				e.Log.Warn("领取工作流运行失败", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-e.kick:
		case <-time.After(e.PollEvery):
		}
	}
}

func (e *Engine) advance(parent context.Context, run *store.WorkflowRun) {
	log := e.Log.With("workflow_run", run.ID, "epoch", run.Epoch)
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	beat := make(chan struct{})
	go func() {
		defer close(beat)
		e.heartbeat(ctx, run, cancel)
	}()
	x := &execution{engine: e, run: run, ctx: ctx, cancel: cancel, results: make(chan result)}
	err := x.drive()
	stopped := context.Cause(ctx)
	cancel(nil)
	<-beat
	switch {
	case err == nil:
	case errors.Is(err, store.ErrConflict), errors.Is(stopped, ErrLost):
		log.Info("工作流运行已被取消或由其他实例接手")
	case parent.Err() != nil:
		// 正常停机：让出租约，别的实例不用等到期。
		if err := e.persist(func(ctx context.Context) error { return e.Store.ReleaseWorkflowRun(ctx, run) }); err != nil {
			log.Warn("让出工作流租约失败", "err", err)
		}
	default:
		// 多半是数据库暂时不可用。不改状态，租约到期后重新领取、从断点继续。
		log.Warn("推进工作流运行中断，等租约到期后重试", "err", err)
	}
}

func (e *Engine) heartbeat(ctx context.Context, run *store.WorkflowRun, cancel context.CancelCauseFunc) {
	expires := time.Now().Add(e.LeaseTTL)
	for sleep(ctx, e.RenewEvery) {
		started := time.Now()
		c, stop := context.WithDeadline(ctx, expires)
		err := e.Store.RenewWorkflowRun(c, run, e.LeaseTTL)
		stop()
		switch {
		case err == nil:
			expires = started.Add(e.LeaseTTL)
		case ctx.Err() != nil:
			return
		case errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrNotFound), !time.Now().Before(expires):
			cancel(ErrLost)
			return
		}
	}
}

// persist 写入状态。用独立的 ctx：停机时已经做完的结果也要存下来，是否还有权写由 epoch 判断。
func (e *Engine) persist(fn func(context.Context) error) error {
	var err error
	for i := range persistTries {
		if i > 0 {
			time.Sleep(time.Duration(i) * 200 * time.Millisecond)
		}
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		err = fn(ctx)
		stop()
		if err == nil || errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return err
}

type result struct {
	n      *Node
	node   *store.WorkflowNode
	output any
	// err 是节点自己的失败；fatal 是状态没能写进数据库。
	err, fatal error
	// waiting 表示容器里有节点在等人处理。
	waiting bool
	// release 在结果提交后调用：给会话变量赋值的节点一次只跑一个。
	release func()
}

// execution 推进一张图：最外层的流程，或容器的一轮。只由 walk 所在的 goroutine 读写。
type execution struct {
	engine *Engine
	run    *store.WorkflowRun
	ctx    context.Context
	cancel context.CancelCauseFunc
	spec   *Spec
	inputs json.RawMessage
	// prefix 加上节点 id 就是数据库里的节点名；最外层为空，容器里形如 each[2].
	prefix  string
	journal *journal
	context *RunContext
	// retry 表示外层容器在重试：上次失败的节点重新执行，成功的不重跑。
	retry    bool
	waiting  bool
	incoming map[string][]Edge
	state    map[string]*store.WorkflowNode
	outputs  map[string]any
	inflight map[string]bool
	results  chan result
}

// drive 推进整个运行到结束或挂起。返回错误表示这次没有推进到底，状态仍以数据库为准。
func (x *execution) drive() error {
	spec, err := Parse(x.run.Spec)
	if err != nil {
		return x.finish(store.WorkflowFailed, nil, "流程定义无效："+err.Error())
	}
	saved, err := x.engine.Store.WorkflowNodes(x.ctx, x.run.ID)
	if err != nil {
		return err
	}
	masked := map[string]any{}
	for _, name := range spec.Secrets() {
		masked[name] = secretMask
	}
	x.context = &RunContext{}
	if len(x.run.Context) > 0 {
		if err := decodeStrict(x.run.Context, x.context); err != nil {
			return x.finish(store.WorkflowFailed, nil, "运行上下文无效："+err.Error())
		}
	}
	x.spec, x.inputs, x.outputs = spec, x.run.Inputs, map[string]any{refSecret: masked, refSys: x.context.system(x.run)}
	x.journal = newJournal(spec, saved, x.context.Conv)
	o, err := x.walk()
	if err != nil {
		return err
	}
	if x.run.Conv, err = json.Marshal(x.journal.conversation()); err != nil {
		return err
	}
	return x.finish(o.status, o.output, o.message)
}

func (x *execution) walk() (*outcome, error) {
	x.incoming, x.state, x.inflight = map[string][]Edge{}, map[string]*store.WorkflowNode{}, map[string]bool{}
	for _, edge := range x.spec.Edges {
		x.incoming[edge.To] = append(x.incoming[edge.To], edge)
	}
	defer x.drain()
	for i := range x.spec.Nodes {
		n := &x.spec.Nodes[i]
		if st := x.journal.get(x.prefix + n.ID); st != nil {
			x.state[n.ID] = st
		}
	}
	// 先取回所有已完成的输出，再接着跑没完成的：节点不一定按先后顺序列出，容器启动时要看到完整的上游。
	for _, done := range []bool{true, false} {
		for i := range x.spec.Nodes {
			n := &x.spec.Nodes[i]
			st := x.state[n.ID]
			if st == nil || (st.Status == store.WorkflowSucceeded || st.Status == store.WorkflowSkipped) != done {
				continue
			}
			if err := x.recover(n); err != nil {
				return nil, err
			}
		}
	}
	for {
		if st := x.failedNode(); st != nil {
			x.cancel(ErrAborted)
			x.drain()
			return &outcome{status: store.WorkflowFailed, message: fmt.Sprintf("节点 %s 失败：%s", st.NodeID, st.Error)}, nil
		}
		if err := x.schedule(); err != nil {
			return nil, err
		}
		if len(x.inflight) == 0 {
			return x.settle(), nil
		}
		select {
		case <-x.ctx.Done():
			return nil, context.Cause(x.ctx)
		case r := <-x.results:
			delete(x.inflight, r.n.ID)
			if err := x.complete(r); err != nil {
				return nil, err
			}
		}
	}
}

// drain 等在跑的节点退出。它们已经做完的结果照样提交，免得停机时白做。
func (x *execution) drain() {
	if len(x.inflight) == 0 {
		return
	}
	x.cancel(nil) // 已经有原因时不会覆盖
	for len(x.inflight) > 0 {
		r := <-x.results
		delete(x.inflight, r.n.ID)
		if r.err == nil && r.fatal == nil && !r.waiting {
			_ = x.complete(r)
		} else if r.release != nil {
			r.release()
		}
	}
}

// recover 处理数据库里已有的状态：取回输出，并决定上次停在执行中的节点怎么办。
func (x *execution) recover(n *Node) error {
	st := x.state[n.ID]
	if st == nil {
		return nil
	}
	if x.retry && (st.Status == store.WorkflowFailed || st.Status == store.WorkflowRunning && (n.Type == TypeAgent || n.Type == TypeWorkflow)) {
		// 上次失败时，在跑的云任务和子工作流已经一起取消，接不上了。
		st.Status = store.WorkflowPending
	}
	switch st.Status {
	case store.WorkflowSucceeded:
		return x.remember(n, st)
	case store.WorkflowSkipped:
		x.outputs[n.ID] = nil
	case store.WorkflowRunning:
		replay := ReplayAttach // 容器：循环体的进度都在，接着跑
		if !isContainer(n) {
			replay = replayOf(n, x.engine.Executors[n.Type].Replay())
		}
		switch {
		case replay == ReplayManual:
			st.Status, st.Error = store.WorkflowUnknown, "执行中服务中断，结果未知，需要人工处理"
			return x.save(st)
		case replay == ReplayAttach:
			x.start(n, st, 0)
		case st.Attempt >= n.Retry+crashBudget:
			return x.fail(n, st, fmt.Sprintf("执行中服务中断 %d 次，不再重试", st.Attempt))
		default:
			st.Status = store.WorkflowPending
		}
	}
	return nil
}

func (x *execution) failedNode() *store.WorkflowNode {
	for i := range x.spec.Nodes {
		if st := x.state[x.spec.Nodes[i].ID]; st != nil && st.Status == store.WorkflowFailed {
			return st
		}
	}
	return nil
}

// schedule 启动所有就绪的节点，并把走不到的节点标成跳过。跳过会影响下游，所以重复到没有变化为止。
func (x *execution) schedule() error {
	for changed := true; changed; {
		changed = false
		for i := range x.spec.Nodes {
			n := &x.spec.Nodes[i]
			st := x.state[n.ID]
			if x.inflight[n.ID] || st != nil && st.Status != store.WorkflowPending {
				continue
			}
			decided, reached := x.reach(n)
			switch {
			case !decided:
			case !reached:
				st := &store.WorkflowNode{NodeID: x.prefix + n.ID, Status: store.WorkflowSkipped}
				if err := x.save(st); err != nil {
					return err
				}
				x.state[n.ID], x.outputs[n.ID] = st, nil
				changed = true
			case len(x.inflight) < maxParallel:
				if st == nil {
					st = &store.WorkflowNode{NodeID: x.prefix + n.ID}
					x.state[n.ID] = st
				}
				x.start(n, st, 0)
			}
		}
	}
	return nil
}

// reach 判断节点的入边是否都有结论，以及是否至少有一条走到。
func (x *execution) reach(n *Node) (decided, reached bool) {
	if n.Type == TypeStart {
		return true, true
	}
	for _, e := range x.incoming[n.ID] {
		from := x.state[e.From]
		switch {
		case from == nil:
			return false, false
		case from.Status == store.WorkflowSkipped:
		case from.Status != store.WorkflowSucceeded:
			return false, false
		case e.When == "" || e.When == route(x.node(e.From), x.outputs[e.From]):
			reached = true
		}
	}
	return true, reached
}

// start 在新的 goroutine 里执行节点。状态已经是 running 的（接上原任务）不增加尝试次数。
func (x *execution) start(n *Node, st *store.WorkflowNode, delay time.Duration) {
	x.inflight[n.ID] = true
	next := *st
	var config json.RawMessage
	var err error
	x.outputs[refConv] = x.journal.conversation()
	if next.Status == store.WorkflowRunning {
		config = next.Input
	} else {
		next.Status, next.Attempt, next.Output, next.Error = store.WorkflowRunning, next.Attempt+1, nil, ""
		if n.Type == TypeStart {
			config = x.inputs
		} else if config, err = resolveConfig(n, x.outputs); err == nil && len(config) > 2*MaxDataBytes {
			err = errors.New("引用展开后的输入超过 2 MiB")
		}
		if err == nil {
			next.Input = config
		}
	}
	attached := st.Status == store.WorkflowRunning
	var scope map[string]any
	if isContainer(n) || usesSecret(n) {
		scope = maps.Clone(x.outputs)
	}
	go func() {
		r := result{n: n, node: &next}
		defer func() { x.results <- r }()
		if !sleep(x.ctx, delay) {
			r.fatal = context.Cause(x.ctx)
			return
		}
		if n.Type == TypeAssign {
			// 追加要基于最新的值：从读取到提交都不能有别的赋值插进来，否则并行追加会丢。
			x.journal.assigning.Lock()
			r.release = x.journal.assigning.Unlock
			if err == nil {
				if config, err = withCurrent(config, x.journal.conversation()); err == nil {
					next.Input = config
				}
			}
		}
		if !attached {
			if r.fatal = x.save(&next); r.fatal != nil {
				return
			}
		}
		if err != nil {
			r.err = Permanent(err)
			return
		}
		if !isContainer(n) {
			if scope == nil {
				r.output, r.err = x.execute(n, &next, config, nil)
			} else {
				r.output, r.err = x.executeWithSecrets(n, &next, scope)
			}
			return
		}
		r.output, r.waiting, r.err = x.container(n, &next, config, scope)
		var stopped roundError
		if errors.As(r.err, &stopped) {
			r.err, r.fatal = nil, stopped.error
		}
	}()
}

// executeWithSecrets 用真实密钥重新展开一遍配置再执行。存进数据库的输入里仍是掩码；
// 从原始配置展开而不是替换存下来的输入，上游内容里写的 {{secret.x}} 才不会被当成引用。
func (x *execution) executeWithSecrets(n *Node, st *store.WorkflowNode, scope map[string]any) (any, error) {
	if x.engine.Secrets == nil {
		return nil, Permanent(errors.New("这次运行不能使用密钥"))
	}
	saved, err := x.engine.Secrets(x.ctx, x.run.WorkflowID)
	if err != nil {
		return nil, fmt.Errorf("读取密钥: %w", err)
	}
	secrets := map[string]any{}
	for name, value := range saved {
		secrets[name] = value
	}
	for _, ref := range configRefs(n) {
		if name, ok := secretName(ref); ok && secrets[name] == nil {
			return nil, Permanent(fmt.Errorf("没有设置密钥 %s", name))
		}
	}
	scope[refSecret] = secrets
	config, err := resolveConfig(n, scope)
	if err != nil {
		return nil, Permanent(err)
	}
	leaks := func(data []byte) bool {
		for _, v := range secrets {
			if text, _ := v.(string); len(text) >= minRedact && bytes.Contains(data, []byte(text)) {
				return true
			}
		}
		return false
	}
	output, err := x.execute(n, st, config, leaks)
	if err != nil {
		clean := errors.New(redact(err.Error(), secrets))
		var permanent permanentError
		if errors.As(err, &permanent) {
			return nil, Permanent(clean)
		}
		return nil, clean
	}
	// 对方可能把请求头原样返回，存下来之前先抹掉。
	raw, err := json.Marshal(output)
	if err != nil {
		return nil, Permanent(err)
	}
	var v any
	if err := decodeStrict(raw, &v); err != nil {
		return nil, Permanent(err)
	}
	return walkStrings(v, func(s string) (any, error) { return redact(s, secrets), nil })
}

func (x *execution) execute(n *Node, st *store.WorkflowNode, config json.RawMessage, leaks func([]byte) bool) (output any, err error) {
	defer func() {
		if p := recover(); p != nil {
			x.engine.Log.Error("工作流节点执行器崩溃", "workflow_run", x.run.ID, "node", n.ID, "panic", p, "stack", string(debug.Stack()))
			output, err = nil, Permanent(errors.New("节点执行器内部错误"))
		}
	}()
	seconds := n.TimeoutSeconds
	if seconds == 0 {
		seconds = MaxTimeout
	}
	task := Task{
		RunID: x.run.ID, OwnerID: x.run.OwnerID, NodeID: st.NodeID, Attempt: st.Attempt, Config: config,
		Key: TaskKey(x.run.ID, st.NodeID, st.Attempt), Timeout: time.Duration(seconds) * time.Second,
		Resume: st.Resume, Prompt: st.Wait, Leaks: leaks, Context: x.context, Idle: x.engine.idle,
	}
	if x.context.Stream {
		seq := 0
		task.Emit = func(text string) {
			seq++
			c, stop := context.WithTimeout(context.WithoutCancel(x.ctx), 5*time.Second)
			defer stop()
			// 片段只是给人先看着，丢了不影响结果。
			if err := x.engine.Store.AppendWorkflowDelta(c, x.run.ID, st.NodeID, st.Attempt, seq, text); err != nil {
				x.engine.Log.Warn("保存流式片段失败", "workflow_run", x.run.ID, "node", st.NodeID, "err", err)
			}
		}
	}
	ex := x.engine.Executors[n.Type]
	ctx := x.ctx
	if ex.Replay() != ReplayAttach { // 接上原任务的节点由执行器自己计时，排队时间不算在内
		c, stop := context.WithTimeout(ctx, task.Timeout)
		defer stop()
		ctx = c
	}
	output, err = ex.Execute(ctx, task)
	if err != nil && x.ctx.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) && !IsPermanent(err) { // 不能重试的错误要保留原样
		err = fmt.Errorf("超过 %d 秒没有完成", seconds)
	}
	return output, err
}

// complete 提交一个节点的结果，必要时安排重试。
func (x *execution) complete(r result) error {
	if r.release != nil {
		defer r.release()
	}
	if r.fatal != nil {
		return r.fatal
	}
	n, st := r.n, r.node
	if r.waiting {
		x.waiting, x.state[n.ID] = true, st
		return nil
	}
	if r.err == nil {
		output, err := encodeOutput(r.output)
		if err == nil {
			st.Status, st.Output = store.WorkflowSucceeded, output
			if n.Type == TypeAssign {
				x.journal.tick()
			}
			if err := x.save(st); err != nil {
				return err
			}
			x.state[n.ID] = st
			if n.Type == TypeAssign {
				if err := x.journal.assign(output); err != nil {
					return err
				}
				x.journal.lastAssign = time.Now().UTC().Truncate(time.Millisecond)
			}
			return x.remember(n, st)
		}
		r.err = Permanent(err)
	}
	var wait Suspend
	if errors.As(r.err, &wait) {
		prompt, err := json.Marshal(wait.Prompt)
		if err != nil {
			return x.fail(n, st, err.Error())
		}
		// 停下来等人不算一次尝试，之后的重试次数不受影响。
		st.Status, st.Attempt, st.Wait, st.WaitUntil, st.Assignees = store.WorkflowWaiting, st.Attempt-1, prompt, wait.Until, wait.Assignees
		st.Resume = nil // 再次停下来时，上次的回应已经不算数
		if err := x.save(st); err != nil {
			return err
		}
		x.state[n.ID] = st
		return nil
	}
	if x.ctx.Err() != nil {
		// 是停机或接管打断了它，不是节点自己失败：保持 running，由接手的一方判断。
		return context.Cause(x.ctx)
	}
	var permanent permanentError
	if errors.As(r.err, &permanent) || st.Attempt > n.Retry {
		return x.fail(n, st, r.err.Error())
	}
	st.Status, st.Error = store.WorkflowPending, clip(r.err.Error())
	if err := x.save(st); err != nil {
		return err
	}
	x.state[n.ID] = st
	x.start(n, st, x.engine.Backoff(st.Attempt))
	return nil
}

// fail 记录节点最终失败。设了 on_error 的节点算完成并保留错误信息，流程继续。
func (x *execution) fail(n *Node, st *store.WorkflowNode, message string) error {
	st.Status, st.Error = store.WorkflowFailed, clip(message)
	switch n.OnError {
	case OnErrorDefault:
		st.Status, st.Output = store.WorkflowSucceeded, n.DefaultOutput
	case OnErrorBranch:
		output, err := json.Marshal(map[string]string{"error_message": st.Error})
		if err != nil {
			return err
		}
		st.Status, st.Output = store.WorkflowSucceeded, output
	}
	if err := x.save(st); err != nil {
		return err
	}
	x.state[n.ID] = st
	if st.Status == store.WorkflowSucceeded {
		return x.remember(n, st)
	}
	return nil
}

// settle 在没有节点可跑时下结论。
func (x *execution) settle() *outcome {
	if x.waiting {
		return &outcome{status: store.WorkflowWaiting}
	}
	var end *store.WorkflowNode
	for i := range x.spec.Nodes {
		n := &x.spec.Nodes[i]
		st := x.state[n.ID]
		if st != nil && (st.Status == store.WorkflowUnknown || st.Status == store.WorkflowWaiting) {
			return &outcome{status: store.WorkflowWaiting}
		}
		if n.Type == TypeEnd {
			end = st
		}
	}
	if end == nil || end.Status != store.WorkflowSucceeded && end.Status != store.WorkflowSkipped {
		return &outcome{status: store.WorkflowFailed, message: "内部错误：流程没有走到 end 节点"}
	}
	return &outcome{status: store.WorkflowSucceeded, output: end.Output}
}

func (x *execution) node(id string) *Node {
	for i := range x.spec.Nodes {
		if x.spec.Nodes[i].ID == id {
			return &x.spec.Nodes[i]
		}
	}
	return nil
}

func (x *execution) remember(n *Node, st *store.WorkflowNode) error {
	v, err := decodeOutput(st.Output)
	if err != nil {
		return fmt.Errorf("读取节点 %s 的输出: %w", st.NodeID, err)
	}
	x.outputs[n.ID] = v
	if st.Error != "" && n.OnError == OnErrorBranch {
		x.outputs[n.ID] = failedOutput(v)
	}
	return nil
}

// decodeOutput 读回节点输出；没有输出（end 被跳过）时是空对象。
func decodeOutput(raw json.RawMessage) (map[string]any, error) {
	v := map[string]any{}
	if len(raw) == 0 {
		return v, nil
	}
	return v, decodeStrict(raw, &v)
}

func (x *execution) save(st *store.WorkflowNode) error {
	err := x.engine.persist(func(ctx context.Context) error { return x.engine.Store.SaveWorkflowNode(ctx, x.run, st) })
	if err == nil {
		x.journal.put(st)
	}
	return err
}

func (x *execution) finish(status string, outputs json.RawMessage, message string) error {
	return x.engine.persist(func(ctx context.Context) error {
		return x.engine.Store.FinishWorkflowRun(ctx, x.run, status, outputs, clip(message))
	})
}

func encodeOutput(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("输出不能编码成 JSON：%w", err)
	}
	if len(b) == 0 || b[0] != '{' {
		return nil, errors.New("输出必须是 JSON 对象")
	}
	if len(b) > MaxDataBytes {
		return nil, errors.New("输出超过 1 MiB")
	}
	return b, nil
}

func clip(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if r := []rune(s); len(r) > maxErrorRunes {
		return string(r[:maxErrorRunes]) + "…"
	}
	return s
}

// sleep 等待 d；ctx 先结束时返回 false。
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return ctx.Err() == nil
	}
}
