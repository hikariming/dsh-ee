package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hikariming/dsh-ee/server/internal/kb"
	"github.com/hikariming/dsh-ee/server/internal/runtime"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 网页对话的附件：员工把文档拖进对话框（或点回形针选文件），浏览器先逐个上传到
// POST /api/runtime/chat/conversations/{id}/uploads，服务端当场转成 Markdown（和知识库同一套转换，
// 不支持的格式、扫描件、超限当场报错），原件和正文存在 DSH_EE_DATA_DIR/runtime-chat-uploads；
// 发消息时带上附件 ID，执行这一轮时 worker 把原件和正文写进机器人的工作目录 .uploads/<轮次>/，并在提示词前面告诉它。
const (
	runtimeChatUploadMax = 50 << 20
	runtimeChatUploadTTL = 24 * time.Hour
	// runtimeChatUploadPendingMax 是一位员工所有还没发出的附件（原件 + 正文）合计的上限，防止只上传不发把数据盘占满。
	runtimeChatUploadPendingMax = 500 << 20
	runtimeChatUploadsDir       = "runtime-chat-uploads"
	runtimeChatUploadName       = 120
	// runtimeChatUploadsWorkDir 是附件在机器人工作目录里的位置（相对路径），按轮次分子目录。
	runtimeChatUploadsWorkDir = ".uploads"
	// runtimeChatUploadPurgeGrace 是一轮结束多久之后回收附件的原件和正文；DB 行不删，历史里还要显示文件名、大小和格式。
	runtimeChatUploadPurgeGrace = 24 * time.Hour
	// runtimeChatUploadPurgeBatch 是后台回收每页读多少条，避免一次把全部历史附件读进内存。
	runtimeChatUploadPurgeBatch = 200
)

func (s *Server) runtimeChatUploadPath(key string) string {
	return filepath.Join(s.opts.DataDir, runtimeChatUploadsDir, key)
}

// removeRuntimeChatUpload 删掉附件的原件和正文，返回真正删掉的文件数。文件已经不在了算 0：
// 上传事务失败、上一轮周期回收已经删过都可能是这种情况，不算错误。
func (s *Server) removeRuntimeChatUpload(u store.RuntimeChatUpload) int {
	removed := 0
	for _, p := range []string{s.runtimeChatUploadPath(u.StorageKey), s.runtimeChatUploadPath(u.StorageKey) + ".md"} {
		switch err := os.Remove(p); {
		case err == nil:
			removed++
		case errors.Is(err, os.ErrNotExist):
			// 已经清理过：回收任务每轮都会重扫历史行，这里幂等。
		default:
			s.log.Warn("删除网页对话附件失败", "path", p, "err", err)
		}
	}
	return removed
}

// auditRuntimeChatTeamAttachment 记录团队线程里的附件上传 / 删除：团队对话的附件是部门共享文件，
// 事后要能回答谁在何时上传、删除了哪个文件。个人线程不记（对话内容与附件保持不审计）；
// 调用方先确认过这是团队线程，detail 只带元数据，不带文件内容和磁盘路径。
func (s *Server) auditRuntimeChatTeamAttachment(r *http.Request, action string, conversationID, botID int64, upload store.RuntimeChatUpload) {
	s.audit(r, action, strconv.FormatInt(upload.ID, 10), map[string]any{
		"conversation_id": conversationID,
		"bot_id":          botID,
		"upload_id":       upload.ID,
		"name":            upload.Name,
		"size":            upload.Size,
		"format":          upload.Format,
	})
}

// runtimeChatUploadFileName 把浏览器给的文件名收成一个能直接当路径最后一段的名字：去掉目录、控制字符和路径分隔符，
// 不以点开头，按字符截短但保留扩展名（转换按扩展名判断格式）。
func runtimeChatUploadFileName(name string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == utf8.RuneError || unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	name = strings.TrimSpace(strings.TrimLeft(b.String(), "."))
	ext := path.Ext(name)
	if utf8.RuneCountInString(ext) > 16 {
		ext = ""
	}
	if runes := []rune(strings.TrimSuffix(name, ext)); len(runes) > runtimeChatUploadName {
		name = string(runes[:runtimeChatUploadName]) + ext
	}
	if strings.TrimSuffix(name, ext) == "" {
		name = "document" + ext
	}
	return name
}

// uploadUnsupported 是格式不支持，uploadUnreadable 是内容读不出来（扫描件、损坏、加密）。
type uploadUnsupported struct{ error }
type uploadUnreadable struct{ error }

// saveRuntimeChatUpload 转换并存下一个附件，网页上传和聊天软件收到的文件共用。
// 调用方先用 beginKBConvert 占好转换名额，并检查过大小。
func (s *Server) saveRuntimeChatUpload(ctx context.Context, owner, conversationID int64, filename string, data []byte) (*store.RuntimeChatUpload, error) {
	name := runtimeChatUploadFileName(filename)
	// 先清过期的，免得一天前扔下的附件一直占着额度
	s.pruneRuntimeChatUploads(ctx)
	// 预检只看原件大小（正文要转换完才知道多大），先拦掉明显超限的，省掉一次转换；
	// 真正的配额检查在写库事务里原子完成（CreateRuntimeChatUploadWithQuota）。
	pending, err := s.store.RuntimeChatPendingUploadBytes(ctx, owner)
	if err != nil {
		return nil, err
	}
	if pending+int64(len(data)) > runtimeChatUploadPendingMax {
		return nil, store.ErrRuntimeChatUploadQuota
	}
	conv, err := convertKB(ctx, name, data, kb.Options{})
	if err != nil {
		if errors.Is(err, kb.ErrUnsupported) || !slices.Contains(kb.Formats, strings.ToLower(path.Ext(name))) {
			return nil, &uploadUnsupported{err}
		}
		return nil, &uploadUnreadable{err}
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	u := &store.RuntimeChatUpload{
		OwnerID: owner, ConversationID: conversationID, Name: name, Size: int64(len(data)),
		Format: conv.Info.Format, Pages: conv.Info.Pages, TextBytes: int64(len(conv.Markdown)), StorageKey: hex.EncodeToString(raw[:]),
	}
	if err := os.MkdirAll(filepath.Join(s.opts.DataDir, runtimeChatUploadsDir), 0o700); err != nil {
		return nil, err
	}
	err = os.WriteFile(s.runtimeChatUploadPath(u.StorageKey), data, 0o600)
	if err == nil {
		err = os.WriteFile(s.runtimeChatUploadPath(u.StorageKey)+".md", []byte(conv.Markdown), 0o600)
	}
	if err == nil {
		// 预检只按原件大小算；转换出的正文也算额度，所以「预检放行、写库时才超」是可能的。
		err = s.store.CreateRuntimeChatUploadWithQuota(ctx, u, runtimeChatUploadPendingMax)
	}
	if err != nil {
		s.removeRuntimeChatUpload(*u)
		return nil, err
	}
	return u, nil
}

func (s *Server) handleRuntimeChatUpload(w http.ResponseWriter, r *http.Request) {
	if !s.runtimeAvailable(w) {
		return
	}
	owner := currentUser(r).ID
	conversation, err := s.store.RuntimeChatConversation(r.Context(), runtimeID(r, "id"), owner)
	if err != nil {
		s.runtimeChatError(w, r, err)
		return
	}
	ok, err := s.runtimeChatEmployee(r)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if !ok {
		s.runtimeChatError(w, r, store.ErrRuntimeChatBotUnavailable)
		return
	}
	tooLarge := func() {
		writeErrCode(w, http.StatusRequestEntityTooLarge, codeRuntimeChatUploadTooLarge, map[string]any{"max_mb": runtimeChatUploadMax >> 20},
			fmt.Sprintf("单个文件不能超过 %d MB", runtimeChatUploadMax>>20))
	}
	tooManyPending := func() {
		writeErrCode(w, http.StatusTooManyRequests, codeRuntimeChatUploadQuota, map[string]any{"max_mb": runtimeChatUploadPendingMax >> 20},
			"还没发出的附件太多了，先发出或删掉一些再上传")
	}
	// 先占转换名额，再读请求体：不先占的话，几十个 50 MB 上传会同时被解析、整份读进内存，
	// 转换闸门（2 个）挡不住内存先被吃光。和知识库上传（handleKBUpload）一个做法：
	// 超限立刻 429、不排队；defer 保证解析失败、配额超限、转换失败等所有提前返回都还回名额。
	release, ok := beginKBConvert()
	if !ok {
		writeErrCode(w, http.StatusTooManyRequests, codeRuntimeChatUploadBusy, nil, "同时在转换的文件太多，请稍后再试")
		return
	}
	defer release()
	r.Body = http.MaxBytesReader(w, r.Body, runtimeChatUploadMax+1<<20)
	file, header, err := r.FormFile("file")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			tooLarge()
			return
		}
		writeErr(w, http.StatusBadRequest, "请用 multipart/form-data 的 file 字段上传文件")
		return
	}
	// 临时文件由认证之后的 withMultipartCleanup 统一清；handler 里别再自己 defer RemoveAll：
	// 它注册在 file.Close 后面，会先于 Close 执行，Windows 上文件还开着就删不掉。
	defer file.Close()
	if header.Size > runtimeChatUploadMax {
		tooLarge()
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, runtimeChatUploadMax+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "读取上传的文件失败")
		return
	}
	if len(data) > runtimeChatUploadMax {
		tooLarge()
		return
	}
	u, err := s.saveRuntimeChatUpload(r.Context(), owner, conversation.ID, header.Filename, data)
	var unsupported *uploadUnsupported
	var unreadable *uploadUnreadable
	switch {
	case errors.Is(err, store.ErrRuntimeChatUploadQuota):
		tooManyPending()
		return
	case errors.As(err, &unsupported):
		writeErrCode(w, http.StatusBadRequest, codeRuntimeChatUploadUnsupported, nil, err.Error())
		return
	case errors.As(err, &unreadable):
		writeErrCode(w, http.StatusBadRequest, codeRuntimeChatUploadUnreadable, nil, "读不出这个文件的内容："+err.Error())
		return
	case err != nil:
		s.internalErr(w, r, err)
		return
	}
	// 团队线程的附件上传记审计；个人线程不记。
	if conversation.Shared {
		s.auditRuntimeChatTeamAttachment(r, auditRuntimeChatUpload, conversation.ID, conversation.BotID, *u)
	}
	writeJSON(w, http.StatusCreated, u)
}

// pruneRuntimeChatUploads 顺手清掉上传了一天还没发出去的附件（关了页面、拖错文件没删）。
func (s *Server) pruneRuntimeChatUploads(ctx context.Context) {
	removed, err := s.store.PruneRuntimeChatUploads(ctx, time.Now().UTC().Add(-runtimeChatUploadTTL))
	if err != nil {
		s.log.Warn("清理网页对话附件失败", "err", err)
	}
	for _, u := range removed {
		s.removeRuntimeChatUpload(u)
	}
}

// purgeRuntimeChatUploads 回收挂在一轮已经结束（成功/失败/取消）且结束超过 grace 的附件：只删原件和正文，
// DB 行保留，历史页还显示文件名、大小和格式。分页读，避免一次把全部历史附件读进内存；文件已经不在
// （上一轮回收删过、磁盘被手动清过）不算失败，返回真正删掉的文件数。
func (s *Server) purgeRuntimeChatUploads(ctx context.Context, grace time.Duration) int {
	before := time.Now().UTC().Add(-grace)
	removed := 0
	var afterID int64
	for ctx.Err() == nil {
		list, err := s.store.RuntimeChatUploadsFinishedBefore(ctx, before, afterID, runtimeChatUploadPurgeBatch)
		if err != nil {
			s.log.Warn("列出要回收的网页对话附件失败", "err", err)
			return removed
		}
		if len(list) == 0 {
			return removed
		}
		for _, u := range list {
			removed += s.removeRuntimeChatUpload(u)
		}
		afterID = list[len(list)-1].ID
		if len(list) < runtimeChatUploadPurgeBatch {
			return removed
		}
	}
	return removed
}

// runRuntimeChatUploadGC 每小时回收一次网页对话的附件：过期的待发附件删行删文件（关了页面、拖错文件没发出去的），
// 已结束轮次的附件只删文件、DB 行留给历史页。多实例下由租约保证只有一个实例执行；启动时先跑一轮，
// 升级后立刻回收积压。
func (s *Server) runRuntimeChatUploadGC(ctx context.Context) {
	for {
		s.runLeased(ctx, leaseRuntimeChatUploadGC, func(ctx context.Context) {
			s.pruneRuntimeChatUploads(ctx)
			if n := s.purgeRuntimeChatUploads(ctx, runtimeChatUploadPurgeGrace); n > 0 {
				s.log.Info("回收了已结束轮次的网页对话附件文件", "files", n)
			}
		})
		timer := time.NewTimer(time.Hour)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *Server) handleRuntimeChatUploadDelete(w http.ResponseWriter, r *http.Request) {
	if !s.runtimeAvailable(w) {
		return
	}
	owner := currentUser(r).ID
	u, err := s.store.DeleteRuntimeChatUpload(r.Context(), owner, runtimeID(r, "id"))
	if err != nil {
		if notFound(err) {
			writeErrCode(w, http.StatusNotFound, codeRuntimeChatUploadUnavailable, nil, "附件不存在或已经发出")
			return
		}
		s.internalErr(w, r, err)
		return
	}
	s.removeRuntimeChatUpload(*u)
	// 删除已经生效，再按附件所属线程判断是不是团队线程。这里不能用 RuntimeChatConversation：它按当前可见性过滤，
	// 员工调岗或机器人取消共享之后就查不到了，团队附件的删除会漏审计（团队文件传递出现缺口）。
	// 读不到对话仍然只 Warn、不影响 204。
	if ownedByTeam, botID, _, err := s.store.RuntimeChatConversationScope(r.Context(), u.ConversationID); err != nil {
		s.log.Warn("读取团队附件所属对话失败，删除未记审计", "conversation_id", u.ConversationID, "err", err)
	} else if ownedByTeam {
		s.auditRuntimeChatTeamAttachment(r, auditRuntimeChatUploadDelete, u.ConversationID, botID, *u)
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeRuntimeChatUploads 把这一轮的附件写进机器人的工作目录 .uploads/<轮次>/，返回要加在提示词前面的说明（没有附件时为空）。
func (s *Server) writeRuntimeChatUploads(ctx context.Context, task *store.RuntimeTask, sandbox runtime.Sandbox, workDir string) (string, error) {
	if task.ChatConversationID == nil {
		return "", nil
	}
	byTask, err := s.store.RuntimeChatUploadsForTasks(ctx, []int64{task.ID})
	if err != nil {
		return "", err
	}
	uploads := byTask[task.ID]
	if len(uploads) == 0 {
		return "", nil
	}
	// 隐藏目录：一次性电脑上工作目录就是产物目录，隐藏路径不会被当成交付物收回文件库。
	rel := path.Join(runtimeChatUploadsWorkDir, strconv.FormatInt(task.ID, 10))
	setup, err := sandbox.Exec(ctx, runtime.Command{Args: []string{"mkdir", "-p", path.Join(workDir, rel)}, Timeout: 10 * time.Second})
	if err != nil || setup.ExitCode != 0 {
		return "", errors.New("preparing chat attachments failed")
	}
	var note strings.Builder
	note.WriteString("The employee attached these documents to the current message. They are in your working directory; next to each original is an extracted-text copy (same path plus .md). Read the .md copy to answer, and open the original only if you need something the text lost:\n")
	used := map[string]bool{}
	for _, u := range uploads {
		name := uniqueRuntimeChatUploadName(used, u.Name, u.ID)
		used[name], used[name+".md"] = true, true
		for _, f := range []struct{ local, remote string }{
			{s.runtimeChatUploadPath(u.StorageKey), path.Join(workDir, rel, name)},
			{s.runtimeChatUploadPath(u.StorageKey) + ".md", path.Join(workDir, rel, name+".md")},
		} {
			data, err := os.ReadFile(f.local)
			if err != nil {
				return "", errors.New("reading chat attachment failed")
			}
			if err := sandbox.WriteFile(ctx, f.remote, data); err != nil {
				return "", errors.New("writing chat attachment failed")
			}
		}
		details := []string{strings.ToUpper(u.Format)}
		if u.Pages > 0 {
			details = append(details, fmt.Sprintf("%d pages", u.Pages))
		}
		details = append(details, fmt.Sprintf("%s, extracted text %s", runtimeChatSize(u.Size), runtimeChatSize(u.TextBytes)))
		fmt.Fprintf(&note, "- %s (%s)\n", path.Join(rel, name), strings.Join(details, ", "))
	}
	note.WriteString("\n")
	return note.String(), nil
}

// uniqueRuntimeChatUploadName 给附件在工作目录里挑一个不撞名的名字：原件和正文副本（加 .md）都不能跟更早的
// 附件撞名（budget.csv 的正文和原件 budget.csv.md 是同一个路径）。撞了就加 "<ID>-" 前缀，前缀后的名字还要
// 继续查重：更早的附件可能正好就叫 "<ID>-同名文件"，只加一次前缀会覆盖它。
func uniqueRuntimeChatUploadName(used map[string]bool, name string, id int64) string {
	if !used[name] && !used[name+".md"] {
		return name
	}
	base := strconv.FormatInt(id, 10) + "-" + name
	name = base
	for n := 2; used[name] || used[name+".md"]; n++ {
		name = strconv.Itoa(n) + "-" + base
	}
	return name
}

func runtimeChatSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
