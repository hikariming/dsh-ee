package jsrun

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRun(t *testing.T) {
	t.Setenv("JSRUN_PROBE", "leak")
	for name, tc := range map[string]struct{ src, want, fail string }{
		"计算":     {src: `return {n: inputs.a * 2, s: inputs.s + '😀'}`, want: `{"n":42,"s":"中文😀"}`},
		"异步":     {src: `const x = await new Promise(r => setTimeout(() => r(5), 1)); return {x}`, want: `{"x":5}`},
		"没有返回值":  {src: `1`, want: `null`},
		"返回函数":   {src: `return () => 1`, want: `null`},
		"YAML":   {src: `return parseYAML("a: [1, x]\nb: {c: true}")`, want: `{"a":[1,"x"],"b":{"c":true}}`},
		"坏 YAML": {src: `return parseYAML("a: [")`, fail: "yaml"},
		"修 JSON": {src: `return [repairJSON("{'b': 1, 'a': [2,}"), repairJSON('没有')]`, want: `[{"b":1,"a":[2]},null]`},
		"摘要":     {src: `return [sha256('中'), hmacSHA256('k', 'v'), base64('中'), unbase64('5Lit')]`, want: `["a567bdaa11367f260f0708391f4d10766b5962f565d9e432f17981a3584fe1e2","c5d4be1992d50d3b41f9a21292fc67a28a1486fc64a0517d37f9af847e0732de","5Lit","中"]`},
		"链式签名":   {src: `return hmacSHA256(hmacSHA256('k', 'a'), 'b', true)`, want: `"693643825562386579861644d1d9f4eb3aeb431f8b5897bbc22a2f2724590a3e"`},
		"抛错":     {src: `throw new Error('坏了')`, fail: "坏了"},
		"语法错误":   {src: `return {`, fail: "SyntaxError"},
		"死循环":    {src: `while (true) {}`, fail: "没有结束"},
		"灾难正则":   {src: `return /^(a+)+$/.test('a'.repeat(40) + 'b')`, fail: "没有结束"},
		"永不返回":   {src: `await new Promise(() => {})`, fail: "没有结束"},
		"微任务死循环": {src: `const f = () => Promise.resolve().then(f); await f()`, fail: "没有"},
		"内存炸弹":   {src: `const a = []; while (true) a.push(new Array(10000).fill(1))`, fail: "内存超过"},
		"无限递归":   {src: `const f = () => f(); f()`, fail: "RangeError"},
		"结果过大":   {src: `return 'x'.repeat(2 << 20)`, fail: "超过 1 MiB"},
		"退出进程":   {src: `(await import('qjs:std')).exit(0)`, fail: ""},
		"读文件":    {src: `const s = await import('qjs:std'); return s.loadFile('/etc/hosts')`, want: `null`},
		"列目录":    {src: `const o = await import('qjs:os'); return o.readdir('/')[0]`, want: `[]`},
		"环境变量":   {src: `const s = await import('qjs:std'); return Object.keys(s.getenviron())`, want: `[]`},
		"联网":     {src: `return typeof fetch + typeof XMLHttpRequest`, want: `"undefinedundefined"`},
		"全局没有工具": {src: `return typeof std + typeof os`, want: `"undefinedundefined"`},
	} {
		t.Run(name, func(t *testing.T) {
			timeout := time.Second
			if tc.fail == "内存超过" {
				timeout = 30 * time.Second // 机器慢时一秒内分配不到上限，会先超时
			}
			out, err := Run(context.Background(), tc.src, json.RawMessage(`{"a":21,"s":"中文"}`), timeout)
			if tc.want != "" {
				if err != nil || string(out) != tc.want {
					t.Fatalf("得到 %s，%v", out, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.fail) {
				t.Fatalf("得到 %s，%v", out, err)
			}
		})
	}
	// 上面那些都没有影响后来的执行
	if out, err := Run(context.Background(), `return 1`, json.RawMessage(`{}`), time.Second); err != nil || string(out) != "1" {
		t.Fatal(string(out), err)
	}
}

func TestRunCancelAndParallel(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	stop := errors.New("用户取消")
	time.AfterFunc(100*time.Millisecond, func() { cancel(stop) })
	began := time.Now()
	if _, err := Run(ctx, `while (true) {}`, json.RawMessage(`{}`), 20*time.Second); !errors.Is(err, stop) || time.Since(began) > 3*time.Second {
		t.Fatal(err, time.Since(began))
	}
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			in, _ := json.Marshal(map[string]int{"i": i})
			out, err := Run(context.Background(), `globalThis.x = (globalThis.x ?? 0) + inputs.i; return globalThis.x`, in, 10*time.Second)
			if want, _ := json.Marshal(i); err != nil || string(out) != string(want) {
				t.Errorf("%d：%s %v", i, out, err)
			}
		})
	}
	wg.Wait()
}
