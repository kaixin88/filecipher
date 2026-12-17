package main

// launch.go — 启动参数状态 (Windows 右键菜单调用 GUI 时使用)
//
// main.go 解析 --encrypt / --decrypt 后写入这两个变量, 窗口创建后把路径加入列表,
// 并把「智能处理」预选为对应模式。

var (
	gLaunchMode  = modeAuto
	gLaunchPaths []string
)
