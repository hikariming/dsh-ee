package workflow

// FormatGuide 是给模型看的流程格式说明，助手改流程时用。和 spec.go 等处的校验保持一致；
// 模型写错了也不要紧，结果总要过一遍 Parse。
const FormatGuide = `流程是一个 JSON 对象：{"version":1,"nodes":[…],"edges":[…]}。
节点：{"id","type","config","retry"?(0–5),"timeout_seconds"?(15–300),"on_error"?("default"|"branch"),"default_output"?(on_error=default 时的输出对象)}。id 以字母开头，只含字母数字下划线连字符，全流程唯一，不能是 iter loop secret sys conv。
连线：{"from","to","when"?}。恰好一个 start、一个 end，无环，每个节点都要能从 start 走到。有分支的节点，出边必须写 when；其他节点不能写。
引用：字符串里写 {{节点id.字段}}，只能引用上游；整个字符串就是一个引用时保留原类型。被跳过的节点引用为 null。另有 {{sys.query|files|user|time|run_id|workflow_id(本流程的编号)|conversation_id|turn(从1计)|dialogue_count(从0计)}}、{{conv.会话变量}}、{{secret.名字}}（只能在 http 节点）。

各类型的 config → 输出字段：
start {"fields":[{"name","label"?,"type":"text|paragraph|number|boolean|select|json|file|files","required"?,"options"?,"default"?,"hint"?,"max_length"?(文本的字数上限)}],"conversation"?:[同 fields],"opening"?,"suggestions"?,"follow_up"?:{"model","instruction"?}(回答后推荐几个追问)} → 各字段
end {"outputs":{"名字":值}}
llm {"model","prompt","system"?,"memory"?(带几轮历史),"temperature"?,"max_tokens"?(推理模型的思考也算在内，容易不够，一般不填),"stop"?,"schema"?(JSON Schema),"images"?} → text, usage；写了 schema 才有 json
answer {"text"}：对话流程里把文字发给用户 → text
template {"template"} → text（只替换引用，没有循环语法）
code {"language":"javascript","source","inputs":{}} → 返回的对象。source 是 JavaScript 函数体，参数叫 inputs，要 return 对象；只有标准 ECMAScript，没有 require、fetch、文件和网络；另有 parseYAML(文本)、repairJSON(文本)（修好残缺或不规范的 JSON 并解析成值，前后有别的文字也能取出，没有 JSON 时返回 null）、sha256(文本)、hmacSHA256(密钥,文本)（返回十六进制；密钥本身是十六进制字节时第三个参数传 true）、base64(文本)、unbase64(文本)，30 秒内要结束。引用只能写在 inputs 里，不能写在 source 里。language 是 python 或 jinja2 的是从 Dify 导入的原文，不能运行，要改写成等价的 JavaScript：保持返回的字段名和类型不变，注意 Python 的切片、取整、真值判断和按字符（不是 UTF-16 单元）计长
if {"match":"all|any","conditions":[{"left","op","right"?}]}，出口 true / false。op：eq ne gt gte lt lte contains not_contains starts_with ends_with in not_in empty not_empty
switch {"cases":[{"id","match","conditions"}]}，出口是各 case 的 id 和 else
classify {"model","query","classes":[{"id","name"}],"instruction"?}，出口是各 class 的 id → class_id, class_name
extract {"model","query","parameters":[{"name","type":"string|number|boolean|object|array[string]|…","description"?,"required"?,"options"?}],"instruction"?} → 各参数
aggregate {"groups":{"名字":[值,值]}}：每组取第一个非空值，用来汇合分支 → 各组
list {"items","filter"?:{"match","conditions":[{"key"?,"op","right"}]},"sort"?:{"key"?,"order":"asc|desc"},"limit"?} → items, first, last, count
knowledge {"query","kb_ids"?,"limit"?}：关键词检索 → text, hits, count
research {"model","question","instruction"?,"kb_ids"?,"max_steps"?(≤20)}：模型自己检索和阅读知识库后作答 → text, sources
assistant {"model","prompt","system"?,"memory"?,"tools"?:[{"connection","tool"} 或 {"workflow_id"}],"kb_ids"?,"max_steps"?(≤20)}：模型自己决定调用哪些工具后作答，只能用只读工具；知道当前时间 → text, steps, usage
document {"files"}：文件转文本 → text, documents。CSV、Excel 得到的是 Markdown 表格，前面有「# 第 m～n 行」标题，不是原始 CSV
http {"method","url","headers"?,"query"?,"body"?,"form"?,"multipart"?:[{"name","value"?,"file"?}],"body_file"?,"save_file"?,"allow_error_status"?} → status, headers, body, json, files。body、form、multipart、body_file 只能用一个；file 和 body_file 引用文件；图片等非文本响应自动存进 files
workflow {"workflow_id","inputs"?}：运行另一个已发布的工作流并等它结束，只能用清单里有的 → 那个流程 end 的各个输出，另有 text（全部输出的 JSON 文本，只有一个文本输出时就是它）
tool {"connection","tool","args"?,"read_only"?}：调用企业系统的工具，只能用清单里有的 → text, json, files。返回的字段名以清单里的说明为准；说明没写时不要在代码里猜，把 text 交给带 schema 的 llm 节点提取
agent {"prompt"}：交给云端 Agent 完成 → summary
human {"title","body"?,"fields"?,"actions":[{"id","label"}],"expires_hours"?}：等人处理，出口是各 action 的 id，设了期限另有 timeout → action, values.字段, by
assign {"set"?:{"会话变量":值},"append"?:{}}：改会话变量
iterate {"items","body":{"nodes","edges"},"output"?(循环体 end 的一个输出名),"parallel"?(≤10),"on_item_error"?("null"|"skip"),"flatten"?}：循环体有自己的 start / end，里面用 {{iter.item}} {{iter.index}} → items, count, failed
loop {"vars":{},"max"(≤100),"until"?:{"match","conditions"},"body"}：循环体里用 {{loop.变量}}；循环体 end 里与变量同名的输出成为下一轮的值 → 各变量, count
on_error=branch 时出口是 success / error，失败信息在 {{节点.error_message}}。`
