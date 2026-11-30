package outbound

import (
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// fakeAdapter 只用来观察「有没有被 Close」，其余方法走 nil 嵌入。
//
// Name() 必须显式实现：autoCloseProxyAdapter.Close() 第一件事就是打日志
// 带上网关名，走嵌入的 nil 接口会直接 panic。
type fakeAdapter struct {
	ProxyAdapter
	closed atomic.Bool
}

func (f *fakeAdapter) Name() string { return "fake-adapter" }

func (f *fakeAdapter) Close() error {
	f.closed.Store(true)
	return nil
}

// fakeIdle extends fakeAdapter with CloseIdle, i.e. it behaves like Tailscale.
type fakeIdle struct {
	fakeAdapter
}

func (f *fakeIdle) CloseIdle() {}

// forceFinalizers 至少跑几轮 GC，给 finalizer 足够的触发机会。
//
// 单次 runtime.GC() 只保证「标记-清除跑过一轮」，finalizer 会在独立的
// goroutine 里排队执行，所以需要留出时间并多来几轮，否则测试会偶发失败。
func forceFinalizers() {
	for i := 0; i < 8; i++ {
		runtime.GC()
		time.Sleep(5 * time.Millisecond)
	}
}

// TestAutoCloseSkipsFinalizerForIdleCloser 回归测试：
// IdleCloser（Tailscale 就是）不能挂 finalizer。
//
// 背景：上游 1.20.2 给所有包装适配器都挂了 finalizer，于是 validateConfig
// 阶段 prepareSetup 创建的 Tailscale 实例在 preparedSetup 过期后被 GC，
// finalizer 顺手把它 Close 并反注册，UI 查状态就变成 「未配置」——
// 而 VPN 其实正常运行。GC 时机不确定，所以线上表现为偶发。
func TestAutoCloseSkipsFinalizerForIdleCloser(t *testing.T) {
	idle := &fakeIdle{}

	// 放在闭包里让包装对象在返回后立刻不可达，否则栈上的引用会拖住它，
	// finalizer 永远不会跑，测试就失去意义。
	func() {
		_ = NewAutoCloseProxyAdapter(idle)
	}()

	forceFinalizers()

	if idle.closed.Load() {
		t.Fatal("IdleCloser adapter was closed by the finalizer; " +
			"this is the 「未配置」 bug — Tailscale instances would be " +
			"unregistered while still in use")
	}
}

// TestAutoCloseFinalizerStillWorksForPlainAdapter 是对照组：
// 非 IdleCloser 的适配器必须仍然由 finalizer 兜底关闭。
//
// 没有这个用例的话，上一条测试即使因为「finalizer 根本没生效」而通过，
// 也看不出来 —— 它证明的是「有意跳过」，不是「整段代码坏了」。
func TestAutoCloseFinalizerStillWorksForPlainAdapter(t *testing.T) {
	plain := &fakeAdapter{}

	func() {
		_ = NewAutoCloseProxyAdapter(plain)
	}()

	forceFinalizers()

	if !plain.closed.Load() {
		t.Fatal("plain adapter should still be closed by the finalizer")
	}
}
