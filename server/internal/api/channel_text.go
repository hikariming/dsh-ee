package api

import (
	"strings"

	"github.com/hikariming/dsh-ee/server/internal/i18n"
)

// 发到聊天软件里的文案。中文界面用中文，其余语言暂用英文。

type channelMsg struct{ zh, en string }

func (m channelMsg) in(lang string, pairs ...string) string {
	text := m.en
	if lang == i18n.Zh {
		text = m.zh
	}
	for i := 0; i+1 < len(pairs); i += 2 {
		pairs[i] = "{" + pairs[i] + "}"
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

var (
	msgBind = channelMsg{
		"你好，我是企业云助手。请先绑定账号：在电脑或手机浏览器打开 {url} ，生成绑定码，然后把「绑定 绑定码」发给我。",
		"Hi, I'm your company's cloud assistant. Link your account first: open {url} in a browser, create a link code, then send me \"bind <code>\"."}
	msgBindGroup = channelMsg{
		"请先私聊我完成账号绑定，再在群里 @ 我。", "Please message me directly to link your account first, then mention me here."}
	msgBound       = channelMsg{"绑定成功，{name}。现在可以直接把工作交给我了，发「帮助」看用法。", "Linked, {name}. Send me your work any time, or \"help\" to see what I can do."}
	msgBindBad     = channelMsg{"绑定码不对或已经过期（10 分钟内有效，只能用一次）。请重新生成。", "That code is wrong or has expired (codes last 10 minutes and work once). Create a new one."}
	msgBindTaken   = channelMsg{"这个聊天账号已经绑定了另一位员工，请联系管理员。", "This chat account is already linked to someone else. Contact your administrator."}
	msgNoAccess    = channelMsg{"你的账号现在不能使用云助手，请联系管理员。管理员账号不能使用，请换成普通员工账号。", "Your account can't use the cloud assistant. Contact your administrator. Administrator accounts are not supported; use a regular account."}
	msgNoTemplate  = channelMsg{"管理员还没有为你的部门设置默认助手。", "Your administrator has not set up an assistant for your department yet."}
	msgExternal    = channelMsg{"我只服务本企业的同事，不能在有外部人员的会话里使用。", "I only work for people in this company and can't be used in chats with external people."}
	msgGroupOff    = channelMsg{"这个群还没有开通。请管理员在后台「移动办公」里开通后再 @ 我。", "This group is not enabled yet. Ask an administrator to enable it under \"Mobile office\"."}
	msgGroupCheck  = channelMsg{"暂时没法确认群里有没有外部人员，这次没有处理。请稍后再试。", "I couldn't check whether this group has external members, so I did not process this. Try again later."}
	msgGroupFiles  = channelMsg{"群里发的文件我不会读取。请把文件私聊发给我。", "I don't read files sent in groups. Send them to me directly."}
	msgUnsupported = channelMsg{"目前支持文字和文档（PDF、Word、Excel、PPT、CSV、纯文本），这类消息还处理不了。", "I can handle text and documents (PDF, Word, Excel, PowerPoint, CSV, plain text), but not this kind of message yet."}
	msgNoFiles     = channelMsg{"附件「{name}」没能读取：{reason}", "I couldn't read the attachment \"{name}\": {reason}"}
	msgBusy        = channelMsg{"上一条还在处理，做完会接着处理这条。想马上改方向，先发「停止」。", "I'm still working on your previous message and will take this one next. Send \"stop\" to change direction now."}
	msgLimit       = channelMsg{"这一小时的消息太多了（上限 {n} 条），请稍后再发。", "You have reached this hour's limit of {n} messages. Try again later."}
	msgWorking     = channelMsg{"收到，正在处理…", "Got it, working on it…"}
	msgTool        = channelMsg{"正在处理…（{tool}）", "Working… ({tool})"}
	msgProcessed   = channelMsg{"已处理完", "Finished"}
	msgFailed      = channelMsg{"这次没有完成：{reason}\n可以再发一次，或换个说法。", "I couldn't finish: {reason}\nSend it again or try rephrasing."}
	msgStopped     = channelMsg{"已停止。", "Stopped."}
	msgNothing     = channelMsg{"现在没有在处理的任务。", "Nothing is running right now."}
	msgRunning     = channelMsg{"正在处理你的任务。发「停止」可以取消。", "I'm working on your task. Send \"stop\" to cancel it."}
	msgPending     = channelMsg{"有 {n} 个操作等你确认：{url}", "{n} actions are waiting for your approval: {url}"}
	msgNew         = channelMsg{"好的，开始新对话。之前的内容不再带上，文件和存档还在。", "Starting a new conversation. I won't use earlier messages; your files and history are kept."}
	msgInternal    = channelMsg{"服务暂时有问题，这条没有处理，请稍后再发。", "Something went wrong and this was not processed. Please try again later."}
	msgReady       = channelMsg{"结果已经准备好，打开查看：{url}", "Your result is ready. Open it here: {url}"}
	msgFile        = channelMsg{"文件「{name}」：{url}", "File \"{name}\": {url}"}
	msgGroupFile   = channelMsg{"生成的文件已私聊发给 {name}。", "The generated files were sent to {name} directly."}
	msgHelp        = channelMsg{
		"直接把要做的事发给我就行，也可以发文档。\n\n· 新对话：不再带上之前的内容\n· 停止：取消正在做的事\n· 状态：看看进度和待确认的操作\n· 帮助：看这份说明\n\n会改动数据的操作，执行前都会先请你确认。完整记录在 {url}",
		"Just tell me what you need. You can send documents too.\n\n· new: start over without earlier messages\n· stop: cancel what's running\n· status: see progress and pending approvals\n· help: show this\n\nI always ask before changing any data. Full history: {url}"}

	msgApproval     = channelMsg{"需要你确认", "Your approval is needed"}
	msgApprovalBody = channelMsg{"**系统**：{system}\n**操作**：{tool}\n\n**参数**：\n```\n{args}\n```", "**System**: {system}\n**Action**: {tool}\n\n**Arguments**:\n```\n{args}\n```"}
	msgApprovalText = channelMsg{"系统：{system}\n操作：{tool}\n参数：{args}", "System: {system}\nAction: {tool}\nArguments: {args}"}
	msgApprovalLong = channelMsg{"系统：{system}\n操作：{tool}\n参数较长，请打开网页核对后再决定。", "System: {system}\nAction: {tool}\nThe arguments are long. Open the page to review them before you decide."}
	msgApprovalHide = channelMsg{"有一个操作需要你确认，请打开网页查看。", "An action needs your approval. Open the page to review it."}
	msgApprovalCode = channelMsg{"回复「批准 {code}」执行，或「拒绝 {code}」取消。24 小时内有效。", "Reply \"approve {code}\" to run it or \"reject {code}\" to cancel. Valid for 24 hours."}
	msgApprove      = channelMsg{"批准", "Approve"}
	msgReject       = channelMsg{"拒绝", "Reject"}
	msgOpen         = channelMsg{"打开网页核对", "Review in browser"}
	msgApproved     = channelMsg{"已批准", "Approved"}
	msgRejected     = channelMsg{"已拒绝，没有执行", "Rejected. Nothing was changed"}
	msgDecided      = channelMsg{"这个操作已经处理过或已过期", "This action was already handled or has expired"}
	msgNotYours     = channelMsg{"只有发起人本人可以确认", "Only the person who asked can decide"}
	msgNoCode       = channelMsg{"没有编号 {code} 的待确认操作，可能已经处理过或已过期。", "There is no pending action {code}. It may have been handled or expired."}
	msgWriteOK      = channelMsg{"你批准的操作已执行（{system} · {tool}）：\n{result}", "The action you approved has run ({system} · {tool}):\n{result}"}
	msgWriteFailed  = channelMsg{"你批准的操作没有成功（{system} · {tool}）：\n{result}", "The action you approved did not succeed ({system} · {tool}):\n{result}"}
	msgWriteUnknown = channelMsg{"你批准的操作结果不确定（{system} · {tool}），请先到系统里核对，不要重复提交。", "The outcome of the action you approved is unknown ({system} · {tool}). Check the system before trying again."}
)

type channelCommand struct {
	name string
	arg  string
}

var channelCommands = map[string]string{
	"新对话": "new", "重新开始": "new", "new": "new", "/new": "new", "reset": "new",
	"停止": "stop", "取消": "stop", "stop": "stop", "/stop": "stop", "cancel": "stop",
	"状态": "status", "status": "status", "/status": "status",
	"帮助": "help", "help": "help", "/help": "help", "?": "help", "？": "help",
}

// parseChannelCommand 只认整句命令，正常说话里带这些词不会误触发。
func parseChannelCommand(text string) (channelCommand, bool) {
	text = strings.ToLower(strings.TrimRight(strings.TrimSpace(text), "。.!！"))
	if name, ok := channelCommands[text]; ok {
		return channelCommand{name: name}, true
	}
	for _, p := range []struct{ word, name string }{
		{"绑定", "bind"}, {"bind", "bind"}, {"/bind", "bind"},
		{"批准", "approve"}, {"同意", "approve"}, {"approve", "approve"},
		{"拒绝", "reject"}, {"reject", "reject"},
	} {
		rest, ok := strings.CutPrefix(text, p.word)
		if !ok {
			continue
		}
		arg := strings.ToUpper(strings.Trim(rest, " :：「」\"“”\t\n"))
		if p.name == "bind" && len(arg) == channelBindCodeLen && strings.Trim(arg, channelBindAlphabet) == "" ||
			p.name != "bind" && len(arg) == 4 && strings.Trim(arg, "0123456789") == "" {
			return channelCommand{name: p.name, arg: arg}, true
		}
	}
	return channelCommand{}, false
}
