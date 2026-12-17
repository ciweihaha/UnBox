// Command unbox 是 Unbox 的桌面主程序入口。
//
// 它只负责把「选出播放器 → 注入依赖 → 创建 app → 开窗 → Run」串起来；
// 应用与窗口的 Wails 选项细节收敛在 internal/shell。
package main

import (
	"log"
	"os"
	"path/filepath"

	"github.com/unbox/unbox/internal/player"
	"github.com/unbox/unbox/internal/player/failover"
	"github.com/unbox/unbox/internal/probe"
	"github.com/unbox/unbox/internal/provider"
	"github.com/unbox/unbox/internal/shell"
	"github.com/unbox/unbox/internal/store"
)

func main() {
	// Linux 下 WebKit 沙箱依赖非特权 userns（Ubuntu 24.04 默认禁用），缺失会裸崩。
	// 启动最早处探测，失败给可操作指引而非等 WebKit 崩了才报错。
	if err := shell.CheckLinuxPrerequisites(); err != nil {
		log.Fatal(err)
	}
	// 播放器预检（跑 mpv --version 子进程）与数据库打开互不依赖，并行做，
	// 窗口出现时间取两者最大值而不是之和（慢盘/杀软扫描时差得明显）。
	type playerResult struct {
		p   player.Player
		err error
	}
	playerCh := make(chan playerResult, 1)
	go func() {
		p, err := shell.PickPlayer()
		playerCh <- playerResult{p, err}
	}()
	st, serr := store.Open(appDataPath())
	if serr != nil {
		log.Printf("数据库初始化失败（收藏/最近不可用）: %v", serr)
	}
	res := <-playerCh
	if res.err != nil {
		log.Printf("播放器初始化失败（继续以未就绪状态启动）: %v", res.err)
	}
	pl := res.p // player.Player，可能 nil
	if res.p != nil {
		pl = failover.New(res.p, probe.NewProber())
	}
	// 初始 Provider 为空：等待前端 ImportSubscription 后重建。
	var pv provider.Provider
	app := shell.NewApp(pl, pv, st)
	shell.OpenWindow(app)

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// appDataPath 返回数据库存放路径（用户配置目录下的 unbox/unbox.db）。
func appDataPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	p := filepath.Join(dir, "unbox")
	if err := os.MkdirAll(p, 0o755); err != nil {
		log.Printf("创建配置目录失败 path=%s: %v", p, err)
	}
	return filepath.Join(p, "unbox.db")
}
