// Package jsrun 在进程内隔离执行一段 JavaScript（docs/workflow-engine.md §5）。
//
// QuickJS 编译成 WebAssembly 后由 wazero 执行：脚本只碰得到自己那块线性内存，没有文件、网络和
// 环境变量；内存、栈和时间都有上限，超出只会让这一次执行失败，不影响服务。
package jsrun

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fastschema/qjs"
	"gopkg.in/yaml.v3"
)

const (
	memoryLimit = 64 << 20
	// MaxTime 是一次执行的上限。脚本占着服务自己的 CPU，不能跟等网络的节点一样久。
	MaxTime = 30 * time.Second
	// MaxOutput 是结果 JSON 的上限。
	MaxOutput = 1 << 20
)

// compile 提前编译引擎。第一次要几百毫秒，不能算在脚本的时限里；之后每次启动约 1 毫秒。
var compile = sync.OnceValue(func() error {
	rt, err := qjs.New(qjs.Option{CloseOnContextDone: true, DisableFilesystem: true})
	if err == nil {
		rt.Close()
	}
	return err
})

// slots 限制同时执行的脚本数，给其他请求留出 CPU 和内存。
var slots = make(chan struct{}, max(2, runtime.NumCPU()/2))

// host 是脚本能调用的几个纯函数：JavaScript 标准库没有，而常见脚本要用。都不碰外部。
func host(name string, args []string) (string, error) {
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch name {
	case "parseYAML":
		var v any
		if err := yaml.Unmarshal([]byte(arg(0)), &v); err != nil {
			return "", errors.New("YAML 格式不对：" + err.Error())
		}
		raw, err := json.Marshal(v)
		return string(raw), err
	case "sha256":
		return fmt.Sprintf("%x", sha256.Sum256([]byte(arg(0)))), nil
	case "hmacSHA256":
		key := []byte(arg(0))
		if arg(2) == "true" { // 密钥是上一步签名得到的十六进制
			var err error
			if key, err = hex.DecodeString(arg(0)); err != nil {
				return "", errors.New("密钥不是十六进制")
			}
		}
		h := hmac.New(sha256.New, key)
		h.Write([]byte(arg(1)))
		return fmt.Sprintf("%x", h.Sum(nil)), nil
	case "base64":
		return base64.StdEncoding.EncodeToString([]byte(arg(0))), nil
	case "unbase64":
		raw, err := base64.StdEncoding.DecodeString(arg(0))
		if err != nil {
			return "", errors.New("不是有效的 base64")
		}
		return strings.ToValidUTF8(string(raw), "\uFFFD"), nil
	}
	return "", errors.New("没有这个函数")
}

// 源码作为异步函数体执行，参数是 inputs。
const runner = `(async () => {
	const source = __source, inputs = JSON.parse(__inputs);
	const host = globalThis.__host, call = (name, args) => { const r = JSON.parse(host(name, JSON.stringify(args.map(String)))); if (r.error) throw new Error(r.error); return r.value };
	for (const name of ['sha256', 'hmacSHA256', 'base64', 'unbase64']) globalThis[name] = (...args) => call(name, args);
	globalThis.parseYAML = text => JSON.parse(call('parseYAML', [text]));
	for (const name of ['__host', '__source', '__inputs', 'std', 'os', 'bjson', 'scriptArgs', 'QJS_PROXY_VALUE']) delete globalThis[name];
	const run = new (async () => {}).constructor('inputs', source);
	return JSON.stringify(await run(inputs) ?? null) ?? 'null';
})()`

// Run 执行 source，返回结果的 JSON。
func Run(ctx context.Context, source string, inputs json.RawMessage, timeout time.Duration) (out json.RawMessage, err error) {
	timeout = min(timeout, MaxTime)
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, fmt.Errorf("代码执行引擎出错：%v", r)
		}
	}()
	if err := compile(); err != nil {
		return nil, fmt.Errorf("启动代码执行引擎: %w", err)
	}
	// 脚本自己的时限先到，这里多留一秒兜底。
	run, stop := context.WithTimeout(ctx, timeout+time.Second)
	defer stop()
	rt, err := qjs.New(qjs.Option{
		Context: run, CloseOnContextDone: true, DisableFilesystem: true,
		MemoryLimit: memoryLimit, MaxExecutionTime: int(timeout.Milliseconds()),
		Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil {
		return nil, fmt.Errorf("启动代码执行引擎: %w", err)
	}
	defer rt.Close()
	c := rt.Context()
	c.Global().SetPropertyStr("__source", c.NewString(source))
	c.Global().SetPropertyStr("__inputs", c.NewString(string(inputs)))
	c.SetFunc("__host", func(this *qjs.This) (*qjs.Value, error) {
		var reply struct {
			Value string `json:"value"`
			Error string `json:"error,omitempty"`
		}
		var args []string
		in := this.Args()
		if len(in) == 2 && json.Unmarshal([]byte(in[1].String()), &args) == nil {
			value, err := host(in[0].String(), args)
			if reply.Value = value; err != nil {
				reply.Error = err.Error()
			}
		}
		raw, err := json.Marshal(reply)
		if err != nil {
			return nil, err
		}
		return this.Context().NewString(string(raw)), nil
	})
	v, err := c.Eval("run.js", qjs.Code(runner))
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	if err != nil {
		return nil, explain(err, timeout)
	}
	text := v.String()
	if len(text) > MaxOutput {
		return nil, errors.New("代码结果超过 1 MiB")
	}
	return json.RawMessage(text), nil
}

// explain 去掉引擎内部的调用栈，常见的限制用中文说明。
func explain(err error, timeout time.Duration) error {
	text := err.Error()
	switch {
	case strings.Contains(text, "InternalError: interrupted"), errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("代码超过 %s 没有结束", timeout)
	case strings.Contains(text, "InternalError: out of memory"):
		return fmt.Errorf("代码用的内存超过 %d MB", memoryLimit>>20)
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if strings.Contains(line, "run.js") || strings.Contains(line, "(native)") {
			continue
		}
		if lines = append(lines, line); len(lines) == 6 {
			break
		}
	}
	return errors.New(strings.Join(lines, "\n"))
}
