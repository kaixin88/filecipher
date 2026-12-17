//go:build windows

package main

// gui.go — 蓝天文件加密解密 Windows 图形界面 (v2.6 现代自绘 UI)
//
// 架构:
//   - windigo 主窗口 (纯 Go Win32 绑定, 无 CGO, 启动毫秒级)
//   - 全部界面元素用 GDI+ 离屏画布双缓冲自绘 (圆角卡片/矢量图标/微软雅黑)
//   - 密码/输出目录输入框使用原生 EDIT 子窗口 (保留输入法/选中/密码圆点)
//   - 后台 goroutine 执行加解密, 主线程 100ms timer 轮询进度刷新
//   - v2.5: 支持文件夹(打包后按 .fcp 加密); 支持资源管理器右键菜单调用与单实例转发
//   - v2.6: 粘贴支持剪贴板里的文件夹/文件地址文本 (复制地址后 Ctrl+V)

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
	"golang.org/x/sys/windows/registry"
)

// ---------- 进度/状态共享变量 (worker goroutine -> UI 线程) ----------

var (
	giStatus   atomic.Int32 // stIdle / stRun / stDoneOK / stDoneErr
	giProgress atomic.Int64 // 0..100
	giCurIdx   atomic.Int32 // 正在处理的文件下标, -1 = 无
	giCurName  atomic.Value // string "正在加密：xxx"
	giResults  atomic.Value // []int8 每个文件的结果快照
	giErrMsg   atomic.Value // string 首个错误
	giOkN      atomic.Int64 // 成功数量
)

const (
	stIdle    = 0
	stRun     = 1
	stDoneOK  = 2
	stDoneErr = 3
)

// ---------- 设计常量 ----------

const (
	uiW  = 920
	uiH  = 700
	rowH = 58

	fontUI   = "Microsoft YaHei UI"
	fontIcon = "Segoe MDL2 Assets"
)

var (
	colBg          = rgb(0xF3, 0xF5, 0xFA)
	colCard        = rgb(0xFF, 0xFF, 0xFF)
	colBorder      = rgb(0xE4, 0xE9, 0xF2)
	colBorder2     = rgb(0xCB, 0xD5, 0xE1)
	colText        = rgb(0x0F, 0x17, 0x2A)
	colText2       = rgb(0x64, 0x74, 0x8B)
	colText3       = rgb(0x94, 0xA3, 0xB8)
	colPrimary     = rgb(0x25, 0x63, 0xEB)
	colPrimaryHov  = rgb(0x1D, 0x4E, 0xD8)
	colPrimaryPrs  = rgb(0x1E, 0x40, 0xAF)
	colPrimaryDis  = rgb(0xA5, 0xB8, 0xF5)
	colPrimarySoft = rgb(0xEF, 0xF6, 0xFF)
	colSuccess     = rgb(0x05, 0x96, 0x69)
	colSuccessSoft = rgb(0xEC, 0xFD, 0xF5)
	colDanger      = rgb(0xDC, 0x26, 0x26)
	colDangerSoft  = rgb(0xFE, 0xF2, 0xF2)
	colWarn        = rgb(0xB4, 0x53, 0x09)
	colWarnSoft    = rgb(0xFF, 0xFB, 0xEB)
	colRowHover    = rgb(0xF1, 0xF5, 0xF9)
	colSegBg       = rgb(0xEE, 0xF2, 0xF7)
	colDivider     = rgb(0xEE, 0xF2, 0xF7)
	colOverlay     = rgba(15, 23, 42, 0x73)
	colWhite       = rgb(0xFF, 0xFF, 0xFF)
)

// Segoe MDL2 Assets 字形
const (
	icLock       = "\uE72E"
	icUnlock     = "\uE785"
	icFolder     = "\uE8B7"
	icFolderOpen = "\uE838"
	icDelete     = "\uE74D"
	icCheck      = "\uE73E"
	icWarn       = "\uE7BA"
	icInfo       = "\uE946"
	icHelp       = "\uE897"
	icClose      = "\uE711"
	icAdd        = "\uE710"
	icPaste      = "\uE77F"
	icUpload     = "\uE898"
	icEye        = "\uE890"
	icEyeOff     = "\uED1A"
	icBolt       = "\uE945"
	icPage       = "\uE7C3"
	icError      = "\uE783"
	icChevron    = "\uE76C"
)

// ---------- 基础类型 ----------

type rect struct{ x, y, w, h int32 }

func (r rect) right() int32       { return r.x + r.w }
func (r rect) bottom() int32      { return r.y + r.h }
func (r rect) in(x, y int32) bool { return x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h }

type fileItem struct {
	path  string
	name  string
	dir   string
	size  int64
	isDir bool
	state int8 // 0 待处理, 1 成功, 2 失败
}

// 交互控件 ID
const (
	idNone = iota
	idHelp
	idPick
	idPickDir
	idPasteEmpty
	idAdd
	idAddDir
	idPaste
	idClear
	idEye
	idSegSame
	idSegCustom
	idBrowse
	idEnc
	idDec
	idAuto
	idModalCancel
	idModalConfirm
	idHelpClose
	idHelpOK
	idRowBase      = 100  // 行内移除按钮 (100+i)
	idRowHoverBase = 1000 // 行主体悬停高亮 (1000+i, 非按钮)
)

const (
	modalNone = iota
	modalConfirm
	modalHelp
)

const (
	toastOK = iota
	toastWarn
	toastErr
	toastInfo
)

type toastMsg struct {
	kind  int
	text  string
	until time.Time
}

type runPlan struct {
	paths     []string
	ops       []bool
	outs      []string
	pw        string
	conflicts int
}

// launchReq 一次来自右键菜单 / 启动参数的「加入列表并预选模式」请求
type launchReq struct {
	mode  int
	paths []string
}

var gApp *app

type app struct {
	wnd   *ui.Main
	hwnd  win.HWND
	hInst win.HINSTANCE
	scale float32

	// 离屏缓冲
	memDC  win.HDC
	memBmp win.HBITMAP
	oldBmp win.HGDIOBJ
	cv     *canvas
	bufW   int32
	bufH   int32

	// 原生输入框
	edPw, edPw2, edOut win.HWND
	hfontEdit          win.HFONT
	whiteBrush         win.HBRUSH
	cursorHand         win.HCURSOR
	cursorArrow        win.HCURSOR

	// 业务状态
	items     []fileItem
	scroll    int32
	showPw    bool
	customOut bool
	busy      bool
	hover     int32
	pressed   int32
	modal     int
	pending   *runPlan
	toast     *toastMsg
	runOps    []bool
	lastOps   []bool

	// 右键菜单启动
	forcedMode int         // modeAuto / modeEnc / modeDec; 非 auto 时「智能处理」按此模式执行
	inbox      []launchReq // 待并入列表的启动请求 (窗口线程消费)

	// 底部状态
	status     string
	statusKind int
	showProg   bool
	progPct    int32
	progErr    bool

	// 布局 (逻辑像素, layout() 计算)
	rHelp                         rect
	cardFiles, cardSet            rect
	rPick, rPickDir, rPasteEmpty  rect
	rAdd, rAddDir, rPaste, rClear rect
	listArea                      rect
	rPwField, rPw2Field, rEye     rect
	rOutField, rSeg, rSeg1, rSeg2 rect
	rBrowse                       rect
	rEnc, rDec, rAuto             rect
	rModalCancel, rModalConfirm   rect
	rHelpClose, rHelpOK           rect
}

// ---------- Win32 动态调用 ----------

var (
	dllUser32               = syscall.NewLazyDLL("user32.dll")
	dllGdi32                = syscall.NewLazyDLL("gdi32.dll")
	dllDwmapi               = syscall.NewLazyDLL("dwmapi.dll")
	procSetProcessDpiAware  = dllUser32.NewProc("SetProcessDpiAwarenessContext")
	procGetDpiForSystem     = dllUser32.NewProc("GetDpiForSystem")
	procTrackMouseEvent     = dllUser32.NewProc("TrackMouseEvent")
	procSetCursor           = dllUser32.NewProc("SetCursor")
	procLoadCursorW         = dllUser32.NewProc("LoadCursorW")
	procSetCapture          = dllUser32.NewProc("SetCapture")
	procReleaseCapture      = dllUser32.NewProc("ReleaseCapture")
	procCreateSolidBrush    = dllGdi32.NewProc("CreateSolidBrush")
	procDwmSetWindowAttr    = dllDwmapi.NewProc("DwmSetWindowAttribute")
	procSendMessageTimeoutW = dllUser32.NewProc("SendMessageTimeoutW")
	procShowWindow          = dllUser32.NewProc("ShowWindow")
	procSetForegroundWindow = dllUser32.NewProc("SetForegroundWindow")
)

type trackMouseEvent struct {
	cbSize      uint32
	dwFlags     uint32
	hwndTrack   uintptr
	dwHoverTime uint32
}

const tmeLeave = 0x00000002

func enableDpiAwareness() int {
	// PER_MONITOR_AWARE_V2 = -4
	procSetProcessDpiAware.Call(^uintptr(3))
	r, _, _ := procGetDpiForSystem.Call()
	if r == 0 {
		return 96
	}
	return int(r)
}

func dwmSet(hwnd win.HWND, attr uint32, val uint32) {
	procDwmSetWindowAttr.Call(uintptr(hwnd), uintptr(attr), uintptr(unsafe.Pointer(&val)), 4)
}

// ---------- 入口 ----------

func runGUI() {
	hideConsole() // 双击启动时消除黑色控制台窗口
	runtime.LockOSThread()
	gpStart()

	dpi := enableDpiAwareness()
	scale := float32(dpi) / 96.0
	if env := os.Getenv("FILECIPHER_UI_SCALE"); env != "" { // 调试用: 模拟高 DPI 缩放
		if f, err := strconv.ParseFloat(env, 64); err == nil && f >= 1.0 && f <= 2.5 {
			scale = float32(f)
		}
	}
	a := &app{
		scale:       scale,
		cursorHand:  loadCursor(32649), // IDC_HAND
		cursorArrow: loadCursor(32512), // IDC_ARROW
		status:      "就绪：拖入文件开始，密码默认 123",
		statusKind:  skIdle,
		hover:       idNone,
		pressed:     idNone,
		forcedMode:  modeAuto,
	}
	gApp = a
	a.hInst, _ = win.GetModuleHandle("")
	a.hfontEdit, _ = makeUIFont(-int32(roundF(14*float64(scale))), co.FW_NORMAL)
	// 输入框背景画刷 (白色)
	if br, _, _ := procCreateSolidBrush.Call(uintptr(colWhite.rgbRef())); br != 0 {
		a.whiteBrush = win.HBRUSH(br)
	}

	style := co.WS_CAPTION | co.WS_SYSMENU | co.WS_MINIMIZEBOX | co.WS_CLIPCHILDREN | co.WS_BORDER | co.WS_VISIBLE
	// windigo 的 Size 是客户区尺寸 (内部自行换算外框)
	clientW, clientH := int(roundF(uiW*float64(scale))), int(roundF(uiH*float64(scale)))

	opts := ui.OptsMain().
		Title(AppName).
		Size(clientW, clientH).
		Style(style).
		ClassIconId(1) // 资源图标 (rsrc.syso)
	if a.whiteBrush != 0 {
		opts = opts.ClassBrush(a.whiteBrush)
	}
	a.wnd = ui.NewMain(opts)
	a.layout()

	// ---- 事件注册 ----
	a.wnd.On().WmCreate(func(p ui.WmCreate) int {
		a.hwnd = a.wnd.Hwnd()
		dragAcceptFiles(a.hwnd, true)
		_ = a.hwnd.SetTimer(1, 100)
		// Win11 原生圆角 + 白色标题栏
		dwmSet(a.hwnd, 33, 2) // DWMWA_WINDOW_CORNER_PREFERENCE = ROUND
		dwmSet(a.hwnd, 35, uint32(colWhite.rgbRef()))
		dwmSet(a.hwnd, 36, uint32(colText.rgbRef()))
		dwmSet(a.hwnd, 34, uint32(colBorder.rgbRef()))
		a.createEdits()
		a.positionEdits()
		a.writePrimaryHwnd()
		if len(gLaunchPaths) > 0 { // 右键菜单 / --encrypt / --decrypt 启动: 自动加入列表
			a.inbox = append(a.inbox, launchReq{mode: gLaunchMode, paths: gLaunchPaths})
			a.invalidate()
		}
		return 0
	})
	a.wnd.On().WmEraseBkgnd(func(p ui.WmEraseBkgnd) int { return 1 })
	a.wnd.On().WmPaint(func() { a.onPaint() })
	a.wnd.On().WmMouseMove(func(p ui.WmMouse) { a.onMouseMove(p.Pos()) })
	a.wnd.On().WmMouseLeave(func() {
		if a.hover != idNone {
			a.hover = idNone
			a.invalidate()
		}
	})
	a.wnd.On().WmLButtonDown(func(p ui.WmMouse) { a.onMouseDown(p.Pos()) })
	a.wnd.On().WmLButtonUp(func(p ui.WmMouse) { a.onMouseUp(p.Pos()) })
	a.wnd.On().WmSetCursor(func(p ui.WmSetCursor) bool {
		pt := p.CursorPos()
		_ = a.hwnd.ScreenToClientPt(&pt)
		lx, ly := a.toLogical(pt.X, pt.Y)
		cur := a.cursorArrow
		if hid := a.hit(lx, ly); hid != idNone && hid < idRowHoverBase {
			cur = a.cursorHand
		}
		if cur != 0 {
			procSetCursor.Call(uintptr(cur))
			return true
		}
		return false
	})
	a.wnd.On().Wm(co.WM(0x020A), func(p ui.Wm) uintptr { // WM_MOUSEWHEEL
		a.onWheel(int16(p.WParam.HiWord()))
		return 0
	})
	a.wnd.On().WmKeyDown(func(p ui.WmKey) {
		switch p.VirtualKeyCode() {
		case co.VK_V:
			if ctrlDown() && a.modal == modalNone {
				a.onPaste()
			}
		case co.VK_ESCAPE:
			if a.modal == modalConfirm {
				a.closeModalCancel()
			} else if a.modal == modalHelp {
				a.setModal(modalNone)
			}
		case co.VK_RETURN:
			if a.modal == modalConfirm {
				a.confirmOverwrite()
			} else if a.modal == modalHelp {
				a.setModal(modalNone)
			}
		}
	})
	a.wnd.On().WmDropFiles(func(p ui.WmDropFiles) { a.onDrop(p.HDrop()) })
	a.wnd.On().WmTimer(1, func() { a.onTick() })
	a.wnd.On().WmCopyData(func(p ui.WmCopyData) bool {
		// 另一个进程(右键菜单)把加密/解密请求转发给本窗口
		cds := p.CopyDataStruct()
		if cds == nil || cds.CbData == 0 || cds.LpData == 0 {
			return false
		}
		buf := unsafe.Slice((*byte)(unsafe.Pointer(cds.LpData)), cds.CbData)
		mode, path, ok := parseLaunchPayload(string(buf))
		if !ok {
			return false
		}
		a.inbox = append(a.inbox, launchReq{mode: mode, paths: []string{path}})
		a.bringToFront()
		return true
	})
	a.wnd.On().WmCtlColorEdit(func(p ui.WmCtlColor) win.HBRUSH {
		_, _ = p.Hdc().SetTextColor(colText.rgbRef())
		_, _ = p.Hdc().SetBkColor(colWhite.rgbRef())
		return a.whiteBrush
	})
	a.wnd.On().Wm(co.WM_COMMAND, func(p ui.Wm) uintptr {
		hi := p.WParam.HiWord()
		if hi == 0x0100 || hi == 0x0200 { // EN_SETFOCUS / EN_KILLFOCUS
			a.invalidate()
		}
		return 0
	})
	a.wnd.On().Wm(co.WM_DESTROY, func(p ui.Wm) uintptr {
		a.removePrimaryHwndFile()
		a.releaseBuffer()
		if a.hfontEdit != 0 {
			_ = a.hfontEdit.DeleteObject()
		}
		gpShutdown()
		return 0
	})

	_, _ = win.CoInitializeEx(co.COINIT_APARTMENTTHREADED | co.COINIT_DISABLE_OLE1DDE)
	a.wnd.RunAsMain()
}

func loadCursor(id uintptr) win.HCURSOR {
	r, _, _ := procLoadCursorW.Call(0, id)
	return win.HCURSOR(r)
}

func makeUIFont(height int32, weight co.FW) (win.HFONT, error) {
	var lf win.LOGFONT
	lf.Height = height
	lf.Weight = weight
	lf.CharSet = co.CHARSET_DEFAULT
	lf.Quality = co.QUALITY_CLEARTYPE
	lf.SetFaceName(fontUI)
	return win.CreateFontIndirect(&lf)
}

func roundF(v float64) float64 {
	if v < 0 {
		return float64(int64(v - 0.5))
	}
	return float64(int64(v + 0.5))
}

func (a *app) toLogical(px, py int32) (int32, int32) {
	return int32(float64(px) / float64(a.scale)), int32(float64(py) / float64(a.scale))
}

func (a *app) invalidate() {
	if a.hwnd != 0 {
		_ = a.hwnd.InvalidateRect(nil, false)
	}
}

// ---------- 原生输入框 ----------

const (
	editIdPw  = 101
	editIdPw2 = 102
	editIdOut = 103
)

func (a *app) createEdits() {
	a.edPw = a.makeEdit(editIdPw, true, "123")
	a.edPw2 = a.makeEdit(editIdPw2, true, "123")
	a.edOut = a.makeEdit(editIdOut, false, "")
}

// editSubclassProc 输入框子类化: 支持拖入文件 / Enter 直接开始 / Tab 切换输入框
// 注意: SUBCLASSPROC 固定有 6 个参数 (hwnd, msg, wp, lp, uIdSubclass, dwRefData)。
// 32 位下回调是 stdcall 由被调方清栈, 少声明参数会少弹 8 字节栈导致栈/堆损坏 (64 位调用方清栈才侥幸不出事)。
var editSubclassProc = syscall.NewCallback(func(hwnd, msg, wp, lp, idSubclass, refData uintptr) uintptr {
	switch msg {
	case 0x0233: // WM_DROPFILES
		if gApp != nil {
			gApp.onDrop(win.HDROP(wp))
		}
		return 0
	case 0x0087: // WM_GETDLGCODE: 让 Tab 键以 WM_KEYDOWN 到达
		if lp != 0 {
			return 4 // DLGC_WANTTAB
		}
	case 0x0100: // WM_KEYDOWN
		if gApp != nil {
			switch wp {
			case 0x0D: // Enter -> 智能处理
				gApp.onStart(gApp.autoMode())
				return 0
			case 0x09: // Tab -> 下一个输入框
				gApp.focusNextEdit(win.HWND(hwnd))
				return 0
			case 0x56: // 'V': 剪贴板里是文件/文件夹, 或复制的是文件/文件夹地址时, 在输入框里 Ctrl+V 也粘贴进列表
				if ctrlDown() && !gApp.isOutEdit(win.HWND(hwnd)) && len(readClipboardPaths()) > 0 {
					gApp.onPaste()
					return 0 // 消费按键, 不让输入框粘贴文本
				}
				// 剪贴板不是文件/路径 (或在输出目录输入框里): 放行, 输入框照常粘贴文本
			}
		}
	case 0x0102: // WM_CHAR: TranslateMessage 会把 Ctrl+V 额外转成 WM_CHAR 0x16 (SYN),
		// EDIT 收到 0x16 会再次触发 WM_PASTE → 导致文件被粘贴两次; 已在 WM_KEYDOWN 处理过, 这里吞掉
		if wp == 0x16 && gApp != nil && !gApp.isOutEdit(win.HWND(hwnd)) && len(readClipboardPaths()) > 0 {
			return 0
		}
	case 0x0302: // WM_PASTE (输入框右键菜单"粘贴"): 剪贴板是文件/文件夹地址时同样粘贴进列表
		if gApp != nil && !gApp.isOutEdit(win.HWND(hwnd)) && len(readClipboardPaths()) > 0 {
			gApp.onPaste()
			return 0
		}
	}
	return win.HWND(hwnd).DefSubclassProc(co.WM(msg), win.WPARAM(wp), win.LPARAM(lp))
})

// focusNextEdit 在密码 / 确认密码 / 输出目录 输入框之间循环切换焦点
func (a *app) focusNextEdit(cur win.HWND) {
	order := []win.HWND{a.edPw, a.edPw2}
	if a.customOut {
		order = append(order, a.edOut)
	}
	for i, h := range order {
		if h == cur {
			next := order[(i+1)%len(order)]
			if next != 0 {
				_, _ = next.SetFocus()
			}
			return
		}
	}
}

func (a *app) makeEdit(ctrlId int, password bool, text string) win.HWND {
	es := co.ES_LEFT | co.ES_AUTOHSCROLL | co.ES_NOHIDESEL
	if password {
		es |= co.ES_PASSWORD
	}
	style := co.WS_CHILD | co.WS_VISIBLE | co.WS_TABSTOP | co.WS(es)
	h, err := win.CreateWindowEx(0, win.ClassNameStr("EDIT"), "", style,
		win.POINT{}, win.SIZE{Cx: 10, Cy: 10}, a.hwnd, win.HMENU(uintptr(ctrlId)), a.hInst, 0)
	if err != nil || h == 0 {
		return 0
	}
	_, _ = h.SendMessage(co.WM_SETFONT, win.WPARAM(a.hfontEdit), win.LPARAM(1))
	_, _ = h.SendMessage(co.WM(0x00D3), 0x0003, win.LPARAM(0)) // EM_SETMARGINS: 左右 0
	_, _ = h.SendMessage(co.WM(0x00C5), 256, 0)                // EM_SETLIMITTEXT
	if password {
		_, _ = h.SendMessage(co.WM(0x00CC), win.WPARAM(0x25CF), 0) // EM_SETPASSWORDCHAR '●'
	}
	_ = h.SetWindowText(text)
	_ = h.SetWindowSubclass(editSubclassProc, 1, nil)
	dragAcceptFiles(h, true)
	return h
}

func (a *app) placeEdit(h win.HWND, r rect) {
	if h == 0 {
		return
	}
	s := a.scale
	_ = h.SetWindowPos(0, win.POINT{X: int32(roundF(float64(r.x) * float64(s))), Y: int32(roundF(float64(r.y) * float64(s)))},
		win.SIZE{Cx: int32(roundF(float64(r.w) * float64(s))), Cy: int32(roundF(float64(r.h) * float64(s)))},
		co.SWP_NOZORDER|co.SWP_NOACTIVATE)
}

func (a *app) positionEdits() {
	a.placeEdit(a.edPw, rect{a.rPwField.x + 14, a.rPwField.y + 7, a.rPwField.w - 14 - 46, a.rPwField.h - 14})
	a.placeEdit(a.edPw2, rect{a.rPw2Field.x + 14, a.rPw2Field.y + 7, a.rPw2Field.w - 28, a.rPw2Field.h - 14})
	a.placeEdit(a.edOut, rect{a.rOutField.x + 12, a.rOutField.y + 7, a.rOutField.w - 24, a.rOutField.h - 14})
	a.syncEditVisibility()
}

// syncEditVisibility 弹层打开时隐藏原生输入框 (否则子窗口会浮在遮罩之上)
func (a *app) syncEditVisibility() {
	show := a.modal == modalNone
	set := func(h win.HWND, visible bool) {
		if h == 0 {
			return
		}
		if visible {
			h.ShowWindow(co.SW_SHOW)
		} else {
			h.ShowWindow(co.SW_HIDE)
		}
	}
	set(a.edPw, show)
	set(a.edPw2, show)
	set(a.edOut, show && a.customOut)
}

// setModal 切换弹层状态并同步输入框可见性
func (a *app) setModal(m int) {
	a.modal = m
	if m != modalNone {
		_, _ = a.hwnd.SetFocus()
	}
	a.syncEditVisibility()
	a.invalidate()
}

func (a *app) editText(h win.HWND) string {
	if h == 0 {
		return ""
	}
	t, err := h.GetWindowText()
	if err != nil {
		return ""
	}
	return t
}

// ---------- 布局 ----------

func (a *app) layout() {
	a.rHelp = rect{uiW - 24 - 112, 22, 112, 38}
	a.cardFiles = rect{24, 80, uiW - 48, 308}
	a.cardSet = rect{24, 400, uiW - 48, 160}
	if len(a.items) == 0 {
		a.rPick = rect{uiW/2 - 229, 288, 140, 42}
		a.rPickDir = rect{uiW/2 - 75, 288, 150, 42}
		a.rPasteEmpty = rect{uiW/2 + 89, 288, 140, 42}
		a.rAdd, a.rAddDir, a.rPaste, a.rClear = rect{}, rect{}, rect{}, rect{}
	} else {
		a.rClear = rect{a.cardFiles.right() - 16 - 60, 95, 60, 30}
		a.rPaste = rect{a.rClear.x - 6 - 60, 95, 60, 30}
		a.rAddDir = rect{a.rPaste.x - 6 - 96, 95, 96, 30}
		a.rAdd = rect{a.rAddDir.x - 6 - 60, 95, 60, 30}
		a.rPick, a.rPickDir, a.rPasteEmpty = rect{}, rect{}, rect{}
	}
	a.listArea = rect{24 + 8, 142, uiW - 48 - 16, 238}
	a.rPwField = rect{88, 418, 360, 38}
	a.rEye = rect{a.rPwField.right() - 40, 421, 34, 32}
	a.rPw2Field = rect{528, 418, 344, 38}
	a.rSeg = rect{112, 474, 204, 38}
	a.rSeg1 = rect{114, 476, 126, 34}
	a.rSeg2 = rect{242, 476, 72, 34}
	a.rOutField = rect{328, 474, 448, 38}
	a.rBrowse = rect{786, 474, 86, 38}
	a.rEnc = rect{484, 612, 110, 46}
	a.rDec = rect{604, 612, 110, 46}
	a.rAuto = rect{724, 612, 172, 46}
	a.rModalCancel = rect{450, 388, 92, 40}
	a.rModalConfirm = rect{552, 388, 100, 40}
	a.rHelpClose = rect{710, 84, 30, 30}
	a.rHelpOK = rect{618, 574, 112, 40}
}

func (a *app) rowRect(i int) rect {
	return rect{a.listArea.x + 4, a.listArea.y + int32(i)*rowH - a.scroll, a.listArea.w - 8, 54}
}

func (a *app) rowRemoveRect(i int) rect {
	r := a.rowRect(i)
	return rect{r.right() - 10 - 28, r.y + 13, 28, 28}
}

func (a *app) maxScroll() int32 {
	m := int32(len(a.items)*rowH) - a.listArea.h + 6
	if m < 0 {
		m = 0
	}
	return m
}

func (a *app) clampScroll() {
	if a.scroll > a.maxScroll() {
		a.scroll = a.maxScroll()
	}
	if a.scroll < 0 {
		a.scroll = 0
	}
}

// ---------- 命中测试 ----------

func (a *app) hit(x, y int32) int32 {
	switch a.modal {
	case modalConfirm:
		if a.rModalCancel.in(x, y) {
			return idModalCancel
		}
		if a.rModalConfirm.in(x, y) {
			return idModalConfirm
		}
		return idNone
	case modalHelp:
		if a.rHelpClose.in(x, y) {
			return idHelpClose
		}
		if a.rHelpOK.in(x, y) {
			return idHelpOK
		}
		return idNone
	}
	if a.rHelp.in(x, y) {
		return idHelp
	}
	if len(a.items) == 0 {
		if a.rPick.in(x, y) {
			return idPick
		}
		if a.rPickDir.in(x, y) {
			return idPickDir
		}
		if a.rPasteEmpty.in(x, y) {
			return idPasteEmpty
		}
	} else {
		if a.rAdd.in(x, y) {
			return idAdd
		}
		if a.rAddDir.in(x, y) {
			return idAddDir
		}
		if a.rPaste.in(x, y) {
			return idPaste
		}
		if a.rClear.in(x, y) {
			return idClear
		}
		if a.listArea.in(x, y) {
			for i := range a.items {
				rr := a.rowRect(i)
				if rr.y < a.listArea.y || rr.bottom() > a.listArea.bottom()+8 {
					continue
				}
				if a.rowRemoveRect(i).in(x, y) {
					return idRowBase + int32(i)
				}
				if rr.in(x, y) {
					return idRowHoverBase + int32(i)
				}
			}
		}
	}
	if a.rEye.in(x, y) {
		return idEye
	}
	if a.rSeg1.in(x, y) {
		return idSegSame
	}
	if a.rSeg2.in(x, y) {
		return idSegCustom
	}
	if a.customOut && a.rBrowse.in(x, y) {
		return idBrowse
	}
	if !a.busy {
		if a.rEnc.in(x, y) {
			return idEnc
		}
		if a.rDec.in(x, y) {
			return idDec
		}
		if a.rAuto.in(x, y) {
			return idAuto
		}
	}
	return idNone
}

// ---------- 鼠标/滚轮事件 ----------

func (a *app) onMouseMove(p win.POINT) {
	lx, ly := a.toLogical(p.X, p.Y)
	h := a.hit(lx, ly)
	if h != a.hover {
		a.hover = h
		a.invalidate()
	}
	// 追踪离开事件
	tme := trackMouseEvent{cbSize: uint32(unsafe.Sizeof(trackMouseEvent{})), dwFlags: tmeLeave, hwndTrack: uintptr(a.hwnd)}
	procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
}

func (a *app) onMouseDown(p win.POINT) {
	lx, ly := a.toLogical(p.X, p.Y)
	h := a.hit(lx, ly)
	// 点击空白区域时把焦点从输入框收回主窗口
	if f := win.GetFocus(); f == a.edPw || f == a.edPw2 || f == a.edOut {
		_, _ = a.hwnd.SetFocus()
	}
	a.pressed = h
	procSetCapture.Call(uintptr(a.hwnd))
	a.invalidate()
}

func (a *app) onMouseUp(p win.POINT) {
	procReleaseCapture.Call()
	lx, ly := a.toLogical(p.X, p.Y)
	h := a.hit(lx, ly)
	was := a.pressed
	a.pressed = idNone
	a.invalidate()
	if was != idNone && was == h {
		a.trigger(was)
	}
}

func (a *app) onWheel(delta int16) {
	if a.modal != modalNone || len(a.items) == 0 {
		return
	}
	step := -int32(delta) / 120 * rowH
	if step == 0 {
		if delta > 0 {
			step = -rowH / 2
		} else if delta < 0 {
			step = rowH / 2
		}
	}
	old := a.scroll
	a.scroll += step
	a.clampScroll()
	if a.scroll != old {
		a.invalidate()
	}
}

func (a *app) trigger(id int32) {
	switch id {
	case idHelp:
		a.setModal(modalHelp)
	case idHelpClose, idHelpOK:
		a.setModal(modalNone)
	case idPick, idAdd:
		a.onAdd()
	case idPickDir, idAddDir:
		a.onAddFolder()
	case idPaste, idPasteEmpty:
		a.onPaste()
	case idClear:
		a.onClear()
	case idEye:
		a.onEye()
	case idSegSame:
		a.setCustomOut(false)
	case idSegCustom:
		a.setCustomOut(true)
	case idBrowse:
		a.onBrowse()
	case idEnc:
		a.onStart(modeEnc)
	case idDec:
		a.onStart(modeDec)
	case idAuto:
		a.onStart(a.autoMode())
	case idModalCancel:
		a.closeModalCancel()
	case idModalConfirm:
		a.confirmOverwrite()
	default:
		if id >= idRowBase && id < idRowHoverBase {
			a.removeAt(int(id - idRowBase))
		}
	}
}

// ---------- 绘制 ----------

func (a *app) ensureBuffer() (win.HDC, int32, int32) {
	rc, err := a.hwnd.GetClientRect()
	if err != nil {
		return 0, 0, 0
	}
	w, h := rc.Right-rc.Left, rc.Bottom-rc.Top
	if w <= 0 || h <= 0 {
		return 0, 0, 0
	}
	if a.memDC != 0 && w == a.bufW && h == a.bufH {
		return a.memDC, w, h
	}
	a.releaseBuffer()
	dc, err := a.hwnd.GetDC()
	if err != nil {
		return 0, 0, 0
	}
	defer func() { _ = a.hwnd.ReleaseDC(dc) }()
	memDC, err := dc.CreateCompatibleDC()
	if err != nil {
		return 0, 0, 0
	}
	bmp, err := dc.CreateCompatibleBitmap(int(w), int(h))
	if err != nil {
		_ = memDC.DeleteDC()
		return 0, 0, 0
	}
	old, _ := memDC.SelectObject(win.HGDIOBJ(bmp))
	a.memDC, a.memBmp, a.oldBmp = memDC, bmp, old
	a.bufW, a.bufH = w, h
	a.cv = newCanvas(memDC, w, h, a.scale)
	return a.memDC, w, h
}

func (a *app) releaseBuffer() {
	if a.cv != nil {
		a.cv.free()
		a.cv = nil
	}
	if a.memDC != 0 {
		if a.oldBmp != 0 {
			_, _ = a.memDC.SelectObject(a.oldBmp)
		}
		if a.memBmp != 0 {
			_ = a.memBmp.DeleteObject()
		}
		_ = a.memDC.DeleteDC()
	}
	a.memDC, a.memBmp, a.oldBmp = 0, 0, 0
	a.bufW, a.bufH = 0, 0
}

func (a *app) onPaint() {
	var ps win.PAINTSTRUCT
	dc, err := a.hwnd.BeginPaint(&ps)
	if err != nil {
		return
	}
	defer a.hwnd.EndPaint(&ps)
	memDC, w, h := a.ensureBuffer()
	if memDC == 0 || a.cv == nil {
		return
	}
	a.layout()
	a.paint(a.cv)
	a.cv.flush()
	_ = dc.BitBlt(win.POINT{X: 0, Y: 0}, win.SIZE{Cx: w, Cy: h}, memDC, win.POINT{X: 0, Y: 0}, co.ROP_SRCCOPY)
}

func (a *app) paint(cv *canvas) {
	cv.clear(colBg)
	a.paintHeader(cv)
	a.paintFilesCard(cv)
	a.paintSettings(cv)
	a.paintFooter(cv)
	if a.toast != nil && time.Now().Before(a.toast.until) && a.modal == modalNone {
		a.paintToast(cv)
	}
	switch a.modal {
	case modalConfirm:
		a.paintConfirm(cv)
	case modalHelp:
		a.paintHelp(cv)
	}
}

func (a *app) paintHeader(cv *canvas) {
	// 品牌图标
	cv.roundRect(24, 22, 40, 40, 11, colPrimary)
	cv.text(icLock, 24, 22, 40, 40, fontIcon, 19, false, colWhite, 1)
	// 标题 + 版本
	cv.text(AppName, 76, 16, 260, 28, fontUI, 20, true, colText, 0)
	tw := cv.measure(AppName, fontUI, 20, true)
	cv.roundRect(76+tw+2, 23, 42, 18, 9, colSegBg)
	cv.text(UIVersion, 76+tw+2, 23, 42, 18, fontUI, 10, true, colText2, 1)
	cv.text("快速、安全、离线的文件加密工具 · AES-256-GCM", 76, 44, 480, 18, fontUI, 12, false, colText2, 0)
	// 使用说明
	a.paintGhost(cv, a.rHelp, "使用说明", icHelp, idHelp, false)
}

// badgeStyle Windows 端文件类型徽章配色与图标 (MDL2 字形)
func badgeStyle(kind string) (bg, fg color, glyph string) {
	switch kind {
	case "lock":
		return colSuccessSoft, colSuccess, icLock
	case "pdf":
		return rgb(0xFE, 0xE2, 0xE2), rgb(0xDC, 0x26, 0x26), ""
	case "doc":
		return rgb(0xDB, 0xEA, 0xFE), rgb(0x25, 0x63, 0xEB), ""
	case "xls":
		return rgb(0xD1, 0xFA, 0xE5), rgb(0x05, 0x96, 0x69), ""
	case "ppt":
		return rgb(0xFF, 0xED, 0xD5), rgb(0xEA, 0x58, 0x0C), ""
	case "zip":
		return rgb(0xFE, 0xF3, 0xC7), rgb(0xD9, 0x77, 0x06), ""
	case "img":
		return rgb(0xF3, 0xE8, 0xFF), rgb(0x93, 0x33, 0xEA), ""
	case "txt":
		return rgb(0xE2, 0xE8, 0xF0), rgb(0x47, 0x55, 0x69), ""
	case "vid":
		return rgb(0xE0, 0xE7, 0xFF), rgb(0x4F, 0x46, 0xE5), ""
	case "aud":
		return rgb(0xFC, 0xE7, 0xF3), rgb(0xDB, 0x27, 0x77), ""
	case "exe":
		return rgb(0xE2, 0xE8, 0xF0), rgb(0x33, 0x41, 0x55), ""
	case "dir":
		return colPrimarySoft, colPrimary, icFolder
	default:
		return rgb(0xEE, 0xF2, 0xF7), rgb(0x64, 0x74, 0x8B), icPage
	}
}

func (a *app) paintFilesCard(cv *canvas) {
	c := a.cardFiles
	cv.card(c.x, c.y, c.w, c.h, 16, colCard, colBorder)
	if len(a.items) == 0 {
		// 空状态
		cx := int32(uiW / 2)
		cv.circle(cx, 170, 34, colPrimarySoft)
		cv.text(icUpload, cx-20, 150, 40, 40, fontIcon, 25, false, colPrimary, 1)
		cv.text("拖入文件或文件夹，或点击选择", 160, 218, 600, 28, fontUI, 16, true, colText, 1)
		cv.text("支持拖入多个文件 / 文件夹 · 也可复制文件或文件夹地址后 Ctrl+V 粘贴", 110, 250, 700, 20, fontUI, 12, false, colText2, 1)
		a.paintPrimary(cv, a.rPick, "选择文件", icFolderOpen, idPick, true)
		a.paintSecondary(cv, a.rPickDir, "选择文件夹", icFolder, idPickDir, true)
		a.paintSecondary(cv, a.rPasteEmpty, "粘贴剪贴板", icPaste, idPasteEmpty, true)
		return
	}
	// 列表头
	cv.text("待处理", 44, 92, 110, 32, fontUI, 14, true, colText, 0)
	tw := cv.measure("待处理", fontUI, 14, true)
	cntText := fmt.Sprintf("%d 项", len(a.items))
	cw := cv.measure(cntText, fontUI, 11, true) + 18
	cv.roundRect(44+tw+8, 97, cw, 22, 11, colPrimarySoft)
	cv.text(cntText, 44+tw+8, 97, cw, 22, fontUI, 11, true, colPrimary, 1)

	a.paintGhost(cv, a.rAdd, "添加", icAdd, idAdd, a.busy)
	a.paintGhost(cv, a.rAddDir, "添加文件夹", icFolder, idAddDir, a.busy)
	a.paintGhost(cv, a.rPaste, "粘贴", icPaste, idPaste, a.busy)
	a.paintGhost(cv, a.rClear, "清空", "", idClear, a.busy)
	cv.fillRect(40, 136, c.w-32, 1, colDivider)

	// 文件行 (裁剪到列表区域)
	cv.clip(a.listArea.x, a.listArea.y, a.listArea.w, a.listArea.h)
	curIdx := int32(-1)
	if a.busy {
		curIdx = giCurIdx.Load()
	}
	for i := range a.items {
		rr := a.rowRect(i)
		if rr.bottom() < a.listArea.y || rr.y > a.listArea.bottom() {
			continue
		}
		it := &a.items[i]
		rid := idRowBase + int32(i)
		rowHover := (a.hover == rid || a.hover == idRowHoverBase+int32(i)) && !a.busy
		if rowHover {
			cv.roundRect(rr.x, rr.y, rr.w, rr.h, 10, colRowHover)
		}
		// 文件类型图标
		bi := fileBadge(it.name, it.isDir)
		tbg, tfg, tglyph := badgeStyle(bi.Kind)
		cv.roundRect(rr.x+12, rr.y+9, 36, 36, 9, tbg)
		if bi.Label != "" {
			cv.text(bi.Label, rr.x+12, rr.y+9, 36, 36, fontUI, 10, true, tfg, 1)
		} else {
			cv.text(tglyph, rr.x+12, rr.y+9, 36, 36, fontIcon, 17, false, tfg, 1)
		}

		// 右侧: 移除按钮 / 大小 / 状态徽章
		rm := a.rowRemoveRect(i)
		rmHover := a.hover == rid && !a.busy
		if rmHover {
			cv.roundRect(rm.x, rm.y, rm.w, rm.h, 8, colDangerSoft)
		}
		colX := colText3
		if rmHover {
			colX = colDanger
		}
		cv.text(icClose, rm.x, rm.y, rm.w, rm.h, fontIcon, 11, false, colX, 1)

		sizeText := humanSize(it.size)
		if it.isDir {
			sizeText = "文件夹"
		}
		sizeRect := rect{rm.x - 8 - 68, rr.y + 16, 68, 22}
		cv.text(sizeText, sizeRect.x, sizeRect.y, sizeRect.w, sizeRect.h, fontUI, 11, false, colText2, 2)

		// 状态徽章
		badgeX := sizeRect.x - 10 - 70
		switch {
		case it.state == 1:
			if a.opsIsEnc(i) {
				a.paintPill(cv, badgeX, rr.y+15, 70, 24, colSuccessSoft, colSuccess, icCheck, "已加密")
			} else {
				a.paintPill(cv, badgeX, rr.y+15, 70, 24, colSuccessSoft, colSuccess, icCheck, "已解密")
			}
		case it.state == 2:
			a.paintPill(cv, badgeX, rr.y+15, 70, 24, colDangerSoft, colDanger, icWarn, "失败")
		case a.busy && curIdx == int32(i):
			a.paintPill(cv, badgeX, rr.y+15, 70, 24, colPrimarySoft, colPrimary, "", "处理中")
		default:
			if a.opsIsEnc(i) {
				a.paintPill(cv, badgeX, rr.y+15, 70, 24, colPrimarySoft, colPrimary, "", "将加密")
			} else {
				a.paintPill(cv, badgeX, rr.y+15, 70, 24, colSuccessSoft, colSuccess, "", "将解密")
			}
		}

		// 文件名 + 路径
		nameW := badgeX - 10 - (rr.x + 60)
		cv.text(it.name, rr.x+60, rr.y+7, nameW, 22, fontUI, 14, true, colText, 0)
		cv.text(it.dir, rr.x+60, rr.y+29, nameW, 18, fontUI, 11, false, colText3, 0)
	}
	cv.unclip()

	// 滚动条
	if a.maxScroll() > 0 {
		contentH := int32(len(a.items) * rowH)
		trackX := c.right() - 12
		trackY := a.listArea.y + 4
		trackH := a.listArea.h - 8
		thumbH := trackH * a.listArea.h / contentH
		if thumbH < 28 {
			thumbH = 28
		}
		thumbY := trackY + (trackH-thumbH)*a.scroll/(contentH-a.listArea.h+8)
		cv.roundRect(trackX, trackY, 4, trackH, 2, colSegBg)
		cv.roundRect(trackX, thumbY, 4, thumbH, 2, colBorder2)
	}
}

// opsIsEnc 该文件在当前选择下是否会被加密 (用于行内徽章文案)
func (a *app) opsIsEnc(i int) bool {
	if i < 0 || i >= len(a.items) {
		return true
	}
	if a.runOps != nil && i < len(a.runOps) && a.busy {
		return a.runOps[i]
	}
	if a.lastOps != nil && i < len(a.lastOps) && a.items[i].state != 0 {
		return a.lastOps[i]
	}
	return !isFCP(a.items[i].path)
}

func (a *app) paintSettings(cv *canvas) {
	c := a.cardSet
	cv.card(c.x, c.y, c.w, c.h, 16, colCard, colBorder)
	focus := win.GetFocus()

	// 第一行: 密码 / 确认密码
	cv.text("密码", 48, 418, 40, 38, fontUI, 13, false, colText2, 0)
	a.paintField(cv, a.rPwField, focus == a.edPw)
	// 眼睛按钮
	eyeHover := a.hover == idEye
	if eyeHover {
		cv.roundRect(a.rEye.x, a.rEye.y, a.rEye.w, a.rEye.h, 8, colSegBg)
	}
	eyeGlyph := icEye
	if a.showPw {
		eyeGlyph = icEyeOff
	}
	cv.text(eyeGlyph, a.rEye.x, a.rEye.y, a.rEye.w, a.rEye.h, fontIcon, 15, false, colText2, 1)

	cv.text("确认密码", 464, 418, 60, 38, fontUI, 13, false, colText2, 0)
	a.paintField(cv, a.rPw2Field, focus == a.edPw2)

	// 第二行: 输出位置
	cv.text("输出位置", 48, 474, 62, 38, fontUI, 13, false, colText2, 0)
	cv.roundRect(a.rSeg.x, a.rSeg.y, a.rSeg.w, a.rSeg.h, 10, colSegBg)
	// 选中项
	selRect := a.rSeg1
	selText := "与源文件同目录"
	unselRect := a.rSeg2
	unselText := "指定目录"
	selID, unselID := int32(idSegSame), int32(idSegCustom)
	if a.customOut {
		selRect, unselRect = a.rSeg2, a.rSeg1
		selText, unselText = unselText, selText
		selID, unselID = unselID, selID
	}
	if a.hover == unselID {
		cv.roundRect(unselRect.x, unselRect.y, unselRect.w, unselRect.h, 8, rgb(0xE2, 0xE8, 0xF0))
	}
	cv.card(selRect.x, selRect.y, selRect.w, selRect.h, 8, colCard, colBorder)
	cv.text(selText, selRect.x, selRect.y, selRect.w, selRect.h, fontUI, 12, true, colPrimary, 1)
	cv.text(unselText, unselRect.x, unselRect.y, unselRect.w, unselRect.h, fontUI, 12, false, colText2, 1)

	if a.customOut {
		a.paintField(cv, a.rOutField, focus == a.edOut)
		a.paintSecondary(cv, a.rBrowse, "浏览…", "", idBrowse, true)
	} else {
		cv.text("加密生成「原名.fcp」 · 解密还原原文件 / 文件夹", 332, 474, 540, 38, fontUI, 12, false, colText3, 0)
	}

	// 第三行: 安全提示
	cv.text(icLock, 48, 524, 14, 24, fontIcon, 11, false, colWarn, 1)
	cv.text("密码一旦遗忘将无法找回，请务必牢记。", 66, 524, 400, 24, fontUI, 12, false, colWarn, 0)
	cv.text("AES-256-GCM · scrypt · 全程本地处理", 480, 524, 392, 24, fontUI, 12, false, colText3, 2)
}

func (a *app) paintField(cv *canvas, r rect, focused bool) {
	if focused {
		cv.roundRect(r.x, r.y, r.w, r.h, 10, colPrimary)
		cv.roundRect(r.x+2, r.y+2, r.w-4, r.h-4, 8, colCard)
	} else {
		cv.card(r.x, r.y, r.w, r.h, 10, colCard, colBorder2)
	}
}

func (a *app) paintFooter(cv *canvas) {
	// 状态行
	dotCol := colText3
	switch a.statusKind {
	case skRun:
		dotCol = colPrimary
	case skOK:
		dotCol = colSuccess
	case skErr:
		dotCol = colDanger
	}
	cv.circle(30, 586, 4, dotCol)
	statCol := colText2
	if a.statusKind == skRun {
		statCol = colText
	} else if a.statusKind == skOK {
		statCol = colSuccess
	} else if a.statusKind == skErr {
		statCol = colDanger
	}
	cv.text(a.status, 44, 574, 560, 24, fontUI, 13, false, statCol, 0)

	if a.showProg {
		pct := a.progPct
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		barX := int32(uiW - 24 - 240)
		fillCol := colPrimary
		if a.busy {
			fillCol = colPrimary
		} else if a.progErr {
			fillCol = colDanger
		} else {
			fillCol = colSuccess
		}
		cv.text(fmt.Sprintf("%d%%", pct), barX-52, 577, 44, 18, fontUI, 12, true, colText2, 2)
		cv.roundRect(barX, 582, 240, 8, 4, colSegBg)
		if pct > 0 {
			fw := int32(240 * pct / 100)
			if fw < 8 {
				fw = 8
			}
			cv.roundRect(barX, 582, fw, 8, 4, fillCol)
		}
	}

	// 底部提示 + 操作按钮
	hint := "提示：混合拖入时，「智能处理」会自动加密普通文件、解密 .fcp 文件"
	if a.forcedMode == modeEnc {
		hint = "已按右键菜单预选「加密」：输入密码后点「智能处理」开始"
	} else if a.forcedMode == modeDec {
		hint = "已按右键菜单预选「解密」：输入密码后点「智能处理」开始"
	}
	cv.text(hint, 24, 612, 448, 46, fontUI, 12, false, colText3, 0)
	a.paintSecondary(cv, a.rEnc, "仅加密", "", idEnc, !a.busy)
	a.paintSecondary(cv, a.rDec, "仅解密", "", idDec, !a.busy)
	a.paintPrimary(cv, a.rAuto, "智能处理", icBolt, idAuto, !a.busy)
}

// ---------- 通用控件绘制 ----------

func (a *app) paintPrimary(cv *canvas, r rect, label, icon string, id int32, enabled bool) {
	bg := colPrimary
	if !enabled {
		bg = colPrimaryDis
	} else if a.pressed == id {
		bg = colPrimaryPrs
	} else if a.hover == id {
		bg = colPrimaryHov
	}
	cv.roundRect(r.x, r.y, r.w, r.h, 12, bg)
	tw := cv.measure(label, fontUI, 14, true)
	var total int32 = tw
	if icon != "" {
		total = 18 + 4 + tw
	}
	sx := r.x + (r.w-total)/2
	if icon != "" {
		cv.text(icon, sx-2, r.y, 18, r.h, fontIcon, 15, false, colWhite, 1)
		sx += 22
	}
	cv.text(label, sx-2, r.y, tw+8, r.h, fontUI, 14, true, colWhite, 0)
}

func (a *app) paintSecondary(cv *canvas, r rect, label, icon string, id int32, enabled bool) {
	bg := colCard
	border := colBorder2
	txt := colText
	if !enabled {
		bg = rgb(0xF8, 0xFA, 0xFC)
		border = colBorder
		txt = colText3
	} else if a.pressed == id {
		bg = colSegBg
	} else if a.hover == id {
		bg = colRowHover
		border = colBorder2
	}
	cv.card(r.x, r.y, r.w, r.h, 12, bg, border)
	tw := cv.measure(label, fontUI, 14, true)
	var total int32 = tw
	if icon != "" {
		total = 18 + 4 + tw
	}
	sx := r.x + (r.w-total)/2
	if icon != "" {
		cv.text(icon, sx-2, r.y, 18, r.h, fontIcon, 15, false, txt, 1)
		sx += 22
	}
	cv.text(label, sx-2, r.y, tw+8, r.h, fontUI, 14, true, txt, 0)
}

func (a *app) paintGhost(cv *canvas, r rect, label, icon string, id int32, disabled bool) {
	col := colText2
	if disabled {
		col = colText3
	} else if a.hover == id || a.pressed == id {
		cv.roundRect(r.x, r.y, r.w, r.h, 8, colSegBg)
		col = colText
	}
	tw := cv.measure(label, fontUI, 12, false)
	var total int32 = tw
	if icon != "" {
		total = 15 + tw
	}
	sx := r.x + (r.w-total)/2
	if icon != "" {
		cv.text(icon, sx-3, r.y, 16, r.h, fontIcon, 11, false, col, 1)
		sx += 15
	}
	cv.text(label, sx-2, r.y, tw+8, r.h, fontUI, 12, false, col, 0)
}

func (a *app) paintPill(cv *canvas, x, y, w, h int32, bg, fg color, glyph, label string) {
	cv.roundRect(x, y, w, h, h/2, bg)
	tw := cv.measure(label, fontUI, 11, true)
	var total int32 = tw
	if glyph != "" {
		total = 12 + 3 + tw
	}
	sx := x + (w-total)/2
	if glyph != "" {
		cv.text(glyph, sx-2, y, 13, h, fontIcon, 9, false, fg, 1)
		sx += 15
	}
	cv.text(label, sx-2, y, tw+8, h, fontUI, 11, true, fg, 0)
}

// ---------- 浮层: Toast / 覆盖确认 / 使用教程 ----------

func (a *app) paintToast(cv *canvas) {
	t := a.toast
	kindCol := colSuccess
	kindSoft := colSuccessSoft
	glyph := icCheck
	switch t.kind {
	case toastWarn:
		kindCol, kindSoft, glyph = colWarn, colWarnSoft, icWarn
	case toastErr:
		kindCol, kindSoft, glyph = colDanger, colDangerSoft, icError
	case toastInfo:
		kindCol, kindSoft, glyph = colPrimary, colPrimarySoft, icInfo
	}
	tw := cv.measure(t.text, fontUI, 13, false)
	w := int32(16 + 22 + 8 + tw + 20)
	h := int32(46)
	if w > uiW-120 {
		w = uiW - 120
		h = 64
	}
	x := (int32(uiW) - w) / 2
	y := int32(12)
	cv.card(x, y, w, h, 12, colCard, colBorder)
	cv.circle(x+16+11, y+h/2, 11, kindSoft)
	cv.text(glyph, x+16, y+h/2-11, 22, 22, fontIcon, 12, false, kindCol, 1)
	if h == 46 {
		cv.text(t.text, x+16+22+8, y, tw+8, h, fontUI, 13, false, colText, 0)
	} else {
		cv.textWrap(t.text, x+16+22+8, y+12, w-16-22-8-16, h-20, fontUI, 13, false, colText, 0)
	}
}

func (a *app) paintConfirm(cv *canvas) {
	cv.fillRect(0, 0, uiW, uiH, colOverlay)
	cv.card(240, 236, 440, 224, 16, colCard, colBorder)
	cv.text("文件已存在", 272, 258, 300, 28, fontUI, 17, true, colText, 0)
	n := 0
	if a.pending != nil {
		n = a.pending.conflicts
	}
	cv.textWrap(fmt.Sprintf("有 %d 个输出文件已存在，继续处理将覆盖它们。", n), 272, 298, 376, 56, fontUI, 13, false, colText2, 0)
	a.paintSecondary(cv, a.rModalCancel, "取消", "", idModalCancel, true)
	a.paintPrimary(cv, a.rModalConfirm, "覆盖", "", idModalConfirm, true)
}

func (a *app) paintHelp(cv *canvas) {
	cv.fillRect(0, 0, uiW, uiH, colOverlay)
	cv.card(160, 62, 600, 576, 16, colCard, colBorder)
	cv.text("使用教程", 192, 82, 300, 30, fontUI, 18, true, colText, 0)
	// 关闭按钮
	if a.hover == idHelpClose {
		cv.roundRect(a.rHelpClose.x, a.rHelpClose.y, a.rHelpClose.w, a.rHelpClose.h, 8, colSegBg)
	}
	cv.text(icClose, a.rHelpClose.x, a.rHelpClose.y, a.rHelpClose.w, a.rHelpClose.h, fontIcon, 11, false, colText2, 1)

	y := int32(126)
	for i, st := range HelpSteps {
		cv.circle(205, y+12, 12, colPrimarySoft)
		cv.text(fmt.Sprintf("%d", i+1), 192, y, 26, 24, fontUI, 12, true, colPrimary, 1)
		cv.text(st.Title, 232, y, 460, 24, fontUI, 14, true, colText, 0)
		cv.textWrap(st.Desc, 232, y+26, 490, 34, fontUI, 12, false, colText2, 0)
		y += 56
	}
	// 底部提示框
	cv.roundRect(192, 498, 536, 54, 10, colWarnSoft)
	cv.text(icLock, 206, 505, 16, 18, fontIcon, 11, false, colWarn, 1)
	cv.text("密码一旦遗忘无法找回，请务必牢记。", 228, 500, 480, 24, fontUI, 12, false, colWarn, 0)
	cv.text("Windows 与 Mac 的 .fcp 文件完全互通，可以互相加密、解密。", 228, 522, 480, 24, fontUI, 12, false, colText2, 0)

	a.paintPrimary(cv, a.rHelpOK, "我知道了", "", idHelpOK, true)
}

// ---------- 动作 ----------

func (a *app) showToast(kind int, text string) {
	d := 3200 * time.Millisecond
	if kind == toastErr || kind == toastWarn {
		d = 4600 * time.Millisecond
	}
	a.toast = &toastMsg{kind: kind, text: text, until: time.Now().Add(d)}
	a.invalidate()
}

func (a *app) setStatus(kind int, text string) {
	a.statusKind = kind
	a.status = text
}

func (a *app) onAdd() {
	if a.busy {
		return
	}
	files := pickFiles(a.hwnd)
	if len(files) > 0 {
		a.ingest(files, "添加")
	}
}

func (a *app) onAddFolder() {
	if a.busy {
		return
	}
	dir := pickFolder(a.hwnd, "选择要处理的文件夹")
	if dir != "" {
		a.ingest([]string{dir}, "添加")
	}
}

// autoMode 「智能处理」实际使用的模式: 右键菜单预选了加密/解密时按预选执行
func (a *app) autoMode() int {
	if a.forcedMode == modeEnc || a.forcedMode == modeDec {
		return a.forcedMode
	}
	return modeAuto
}

func (a *app) onDrop(hDrop win.HDROP) {
	paths, err := hDrop.DragQueryFile()
	defer hDrop.DragFinish()
	if err != nil || len(paths) == 0 || a.busy {
		return
	}
	a.ingest(paths, "拖入")
}

func (a *app) onPaste() {
	if a.busy {
		return
	}
	paths := readClipboardPaths()
	if len(paths) == 0 {
		a.showToast(toastWarn, "剪贴板里没有可用的文件或文件夹：请先复制文件，或复制文件夹地址后再粘贴")
		return
	}
	a.ingest(paths, "粘贴")
}

// isOutEdit 判断是否是「输出目录」输入框 (该输入框要能正常粘贴路径文本)
func (a *app) isOutEdit(h win.HWND) bool {
	return a.edOut != 0 && h == a.edOut
}

func (a *app) ingest(paths []string, verb string) {
	a.ingestEx(paths, verb, false)
}

// ingestEx 把路径加入列表; keepMode=true 时不重置右键菜单预选模式
func (a *app) ingestEx(paths []string, verb string, keepMode bool) {
	if !keepMode {
		a.forcedMode = modeAuto
	}
	added := 0
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		dup := false
		for _, it := range a.items {
			if it.path == p {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		it := fileItem{path: p, name: filepath.Base(p), dir: filepath.Dir(p), isDir: st.IsDir()}
		if !it.isDir {
			it.size = st.Size()
		}
		a.items = append(a.items, it)
		added++
	}
	if added == 0 {
		if len(paths) > 0 {
			a.setStatus(skIdle, "已在列表中，未重复添加")
			a.invalidate()
		}
		return
	}
	a.scroll = a.maxScroll()
	a.lastOps = nil
	a.setStatus(skIdle, fmt.Sprintf("已%s %d 项，共 %d 项待处理", verb, added, len(a.items)))
	a.invalidate()
}

func (a *app) removeAt(i int) {
	if a.busy || i < 0 || i >= len(a.items) {
		return
	}
	a.items = append(a.items[:i], a.items[i+1:]...)
	if len(a.items) == 0 {
		a.lastOps = nil
		a.scroll = 0
		a.forcedMode = modeAuto
		a.setStatus(skIdle, "就绪：拖入文件开始，密码默认 123")
	} else {
		a.setStatus(skIdle, fmt.Sprintf("已移除，剩余 %d 项", len(a.items)))
	}
	a.clampScroll()
	a.invalidate()
}

func (a *app) onClear() {
	if a.busy || len(a.items) == 0 {
		return
	}
	a.items = nil
	a.lastOps = nil
	a.forcedMode = modeAuto
	a.scroll = 0
	a.showProg = false
	a.setStatus(skIdle, "就绪：拖入文件开始，密码默认 123")
	a.invalidate()
}

func (a *app) onEye() {
	a.showPw = !a.showPw
	var ch uintptr
	if a.showPw {
		ch = 0
	} else {
		ch = 0x25CF
	}
	for _, h := range []win.HWND{a.edPw, a.edPw2} {
		if h != 0 {
			_, _ = h.SendMessage(co.WM(0x00CC), win.WPARAM(ch), 0)
			_ = h.InvalidateRect(nil, true)
		}
	}
	a.invalidate()
}

func (a *app) setCustomOut(custom bool) {
	if a.customOut == custom {
		return
	}
	a.customOut = custom
	a.positionEdits()
	a.invalidate()
}

func (a *app) onBrowse() {
	if a.busy {
		return
	}
	dir := pickFolder(a.hwnd, "选择输出目录")
	if dir != "" && a.edOut != 0 {
		_ = a.edOut.SetWindowText(dir)
		a.invalidate()
	}
}

// ---------- 启动处理 ----------

func (a *app) onStart(mode int) {
	if a.busy {
		return
	}
	if len(a.items) == 0 {
		a.showToast(toastWarn, "请先添加要处理的文件")
		return
	}
	paths := make([]string, len(a.items))
	for i := range a.items {
		paths[i] = a.items[i].path
	}
	ops := buildOps(paths, mode)
	needEnc := false
	for i, op := range ops {
		if op {
			needEnc = true
		} else if a.items[i].isDir {
			a.showToast(toastWarn, "文件夹只能加密，不能解密；请点「仅加密」或检查是否选错")
			return
		}
	}
	pw := a.editText(a.edPw)
	if pw == "" {
		a.showToast(toastWarn, "请输入密码")
		if a.edPw != 0 {
			_, _ = a.edPw.SetFocus()
		}
		return
	}
	if needEnc {
		pw2 := a.editText(a.edPw2)
		if pw2 == "" {
			a.showToast(toastWarn, "请再次输入密码确认")
			if a.edPw2 != 0 {
				_, _ = a.edPw2.SetFocus()
			}
			return
		}
		if pw != pw2 {
			a.showToast(toastWarn, "两次输入的密码不一致，请检查确认密码")
			if a.edPw2 != 0 {
				_, _ = a.edPw2.SetFocus()
			}
			return
		}
	}
	outdir := ""
	if a.customOut {
		outdir = strings.TrimSpace(a.editText(a.edOut))
		if outdir == "" {
			a.showToast(toastWarn, "请选择输出目录，或切回「与源文件同目录」")
			return
		}
		if st, err := os.Stat(outdir); err != nil || !st.IsDir() {
			a.showToast(toastWarn, "输出目录不存在或不可用，请重新选择")
			return
		}
	}
	outs := make([]string, len(paths))
	conflicts := 0
	for i, p := range paths {
		outs[i] = defaultOutpath(p, ops[i], outdir)
		if _, err := os.Stat(outs[i]); err == nil {
			conflicts++
		}
	}
	plan := &runPlan{paths: paths, ops: ops, outs: outs, pw: pw}
	if conflicts > 0 {
		plan.conflicts = conflicts
		a.pending = plan
		a.setModal(modalConfirm)
		return
	}
	a.launch(plan)
}

func (a *app) closeModalCancel() {
	a.pending = nil
	a.setStatus(skIdle, "已取消")
	a.setModal(modalNone)
}

func (a *app) confirmOverwrite() {
	plan := a.pending
	a.pending = nil
	a.setModal(modalNone)
	if plan == nil {
		return
	}
	a.launch(plan)
}

func (a *app) launch(plan *runPlan) {
	a.busy = true
	a.runOps = plan.ops
	a.lastOps = plan.ops
	a.showProg = true
	a.progPct = 0
	a.progErr = false
	for i := range a.items {
		a.items[i].state = 0
	}
	giStatus.Store(stRun)
	giProgress.Store(0)
	giCurIdx.Store(-1)
	giOkN.Store(0)
	giCurName.Store("")
	giErrMsg.Store("")
	giResults.Store(make([]int8, len(plan.paths)))

	encN, decN := 0, 0
	for _, op := range plan.ops {
		if op {
			encN++
		} else {
			decN++
		}
	}
	if encN > 0 && decN > 0 {
		a.setStatus(skRun, fmt.Sprintf("准备中… 自动识别：加密 %d 项 / 解密 %d 项", encN, decN))
	} else if encN > 0 {
		a.setStatus(skRun, fmt.Sprintf("准备中… 加密 %d 项", encN))
	} else {
		a.setStatus(skRun, fmt.Sprintf("准备中… 解密 %d 项", decN))
	}
	a.invalidate()
	go a.worker(plan)
}

// ---------- 后台处理 ----------

func (a *app) worker(plan *runPlan) {
	sizes := make([]int64, len(plan.paths))
	totalBytes := int64(0)
	for i, p := range plan.paths {
		sizes[i] = pathSize(p)
		totalBytes += sizes[i]
	}
	if totalBytes <= 0 {
		totalBytes = 1
	}
	results := make([]int8, len(plan.paths))
	doneBefore := int64(0)
	okN := 0
	var firstErr string
	for i, p := range plan.paths {
		giCurIdx.Store(int32(i))
		base := doneBefore
		name := filepath.Base(p)
		if plan.ops[i] {
			giCurName.Store("正在加密：" + name)
		} else {
			giCurName.Store("正在解密：" + name)
		}
		progress := func(done, total int64) {
			pct := int((base + done) * 100 / totalBytes)
			if pct > 100 {
				pct = 100
			}
			giProgress.Store(int64(pct))
		}
		var err error
		if plan.ops[i] {
			err = encryptPath(p, plan.outs[i], plan.pw, progress)
		} else {
			err = decryptPath(p, plan.outs[i], plan.pw, progress)
		}
		if err != nil {
			results[i] = 2
			if firstErr == "" {
				firstErr = fmt.Sprintf("%s：%v", filepath.Base(p), err)
			}
		} else {
			results[i] = 1
			okN++
		}
		giResults.Store(append([]int8(nil), results...))
		doneBefore += sizes[i]
	}
	giCurIdx.Store(-1)
	giOkN.Store(int64(okN))
	giProgress.Store(100)
	if firstErr != "" {
		giErrMsg.Store(firstErr)
		giStatus.Store(stDoneErr)
	} else {
		giStatus.Store(stDoneOK)
	}
}

// onTick 100ms 定时器: 同步后台进度到界面
func (a *app) onTick() {
	changed := false
	now := time.Now()
	if a.toast != nil && !now.Before(a.toast.until) {
		a.toast = nil
		changed = true
	}
	st := giStatus.Load()
	switch st {
	case stRun:
		pct := int32(giProgress.Load())
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		if a.progPct != pct {
			a.progPct = pct
			changed = true
		}
		if v := giResults.Load(); v != nil {
			if snap, ok := v.([]int8); ok && len(snap) == len(a.items) {
				for i := range snap {
					if a.items[i].state != snap[i] {
						a.items[i].state = snap[i]
						changed = true
					}
				}
			}
		}
		if v := giCurName.Load(); v != nil {
			if name, ok := v.(string); ok && name != "" {
				txt := fmt.Sprintf("%s  %d%%", name, pct)
				if a.status != txt {
					a.statusKind = skRun
					a.status = txt
					changed = true
				}
			}
		}
	case stDoneOK, stDoneErr:
		giStatus.Store(stIdle)
		a.busy = false
		a.progPct = 100
		a.progErr = st == stDoneErr
		if v := giResults.Load(); v != nil {
			if snap, ok := v.([]int8); ok && len(snap) == len(a.items) {
				for i := range snap {
					a.items[i].state = snap[i]
				}
			}
		}
		if st == stDoneOK {
			n := int(giOkN.Load())
			a.setStatus(skOK, fmt.Sprintf("完成：成功处理 %d 项", n))
			a.showToast(toastOK, fmt.Sprintf("成功处理 %d 项", n))
		} else {
			okN := int(giOkN.Load())
			failN := len(a.items) - okN
			errMsg := ""
			if v := giErrMsg.Load(); v != nil {
				if s, ok := v.(string); ok {
					errMsg = s
				}
			}
			a.setStatus(skErr, fmt.Sprintf("完成：成功 %d 项，失败 %d 项", okN, failN))
			a.showToast(toastErr, fmt.Sprintf("成功 %d 项，失败 %d 项：%s", okN, failN, errMsg))
		}
		changed = true
	}
	// 处理右键菜单 / 启动参数 / 转发来的请求 (空闲时才并入, 避免与正在运行的任务冲突)
	if !a.busy && len(a.inbox) > 0 {
		req := a.inbox[0]
		a.inbox = a.inbox[1:]
		a.applyLaunch(req.mode, req.paths)
		changed = true
	}
	if changed {
		a.invalidate()
	}
}

// ---------- 文件工具 ----------

// 隐藏控制台窗口: 若程序以 console 子系统编译且被双击, Windows 会
// 新建一个黑色控制台窗口, 这里在 GUI 启动时立即销毁它 (双击零黑框)
func hideConsole() {
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("FreeConsole")
	_, _, _ = proc.Call()
}

// 传统拖放注册: 资源管理器拖文件到窗口 -> 触发 WM_DROPFILES (无需 OLE 初始化)
func dragAcceptFiles(hwnd win.HWND, accept bool) {
	proc := syscall.NewLazyDLL("shell32.dll").NewProc("DragAcceptFiles")
	b := uintptr(0)
	if accept {
		b = 1
	}
	_, _, _ = proc.Call(uintptr(hwnd), b)
}

// readClipboardFiles 读取剪贴板中资源管理器复制的文件路径 (CF_HDROP)
func readClipboardFiles() []string {
	hClip, err := win.OpenClipboard(win.HWND(0))
	if err != nil {
		return nil
	}
	defer hClip.CloseClipboard()
	avail, err := hClip.IsClipboardFormatAvailable(co.CF_HDROP)
	if err != nil || !avail {
		return nil
	}
	data, err := hClip.GetClipboardData(co.CF_HDROP)
	if err != nil || len(data) < 20 {
		return nil
	}
	return parseHDROP(data)
}

// readClipboardText 读取剪贴板里的纯文本 (CF_UNICODETEXT)
func readClipboardText() string {
	hClip, err := win.OpenClipboard(win.HWND(0))
	if err != nil {
		return ""
	}
	defer hClip.CloseClipboard()
	avail, err := hClip.IsClipboardFormatAvailable(co.CF_UNICODETEXT)
	if err != nil || !avail {
		return ""
	}
	data, err := hClip.GetClipboardData(co.CF_UNICODETEXT)
	if err != nil || len(data) < 2 {
		return ""
	}
	u := make([]uint16, len(data)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(data[i*2:])
	}
	for i, c := range u {
		if c == 0 {
			u = u[:i]
			break
		}
	}
	return string(utf16.Decode(u))
}

// readClipboardPaths 读取剪贴板里的可用路径: 优先资源管理器复制的文件 (CF_HDROP),
// 否则把剪贴板文本当作路径解析 (复制文件夹地址 / 资源管理器地址栏 / 属性里的位置)
func readClipboardPaths() []string {
	if files := readClipboardFiles(); len(files) > 0 {
		return files
	}
	if txt := readClipboardText(); txt != "" {
		return parsePathText(txt)
	}
	return nil
}

// 解析剪贴板 CF_HDROP: 前 20 字节 DROPFILES 结构 + 之后的文件列表
func parseHDROP(data []byte) []string {
	pFiles := binary.LittleEndian.Uint32(data[0:4])
	fWide := binary.LittleEndian.Uint32(data[16:20]) != 0 // fWide 在偏移 16
	if int(pFiles) > len(data) {
		return nil
	}
	blob := data[pFiles:]
	var out []string
	if fWide { // UTF-16LE, 双 null 结尾
		n := len(blob) / 2
		u := make([]uint16, n)
		for i := 0; i < n; i++ {
			u[i] = binary.LittleEndian.Uint16(blob[i*2:])
		}
		start := 0
		for i := 0; i <= len(u); i++ {
			if i == len(u) || u[i] == 0 {
				if i == start {
					break // 空段 = 双 null = 列表结束
				}
				out = append(out, string(utf16.Decode(u[start:i])))
				start = i + 1
			}
		}
	} else { // ANSI 兜底 (极少见)
		cur := make([]byte, 0)
		for _, b := range blob {
			if b == 0 {
				if len(cur) == 0 {
					break
				}
				out = append(out, string(cur))
				cur = cur[:0]
			} else {
				cur = append(cur, b)
			}
		}
	}
	return out
}

func pickFiles(hwndOwner win.HWND) []string {
	rel := win.NewOleReleaser()
	defer rel.Release()
	var fod *win.IFileOpenDialog
	if err := win.CoCreateInstance(rel, &co.CLSID_FileOpenDialog, nil,
		co.CLSCTX_INPROC_SERVER, &fod); err != nil {
		return nil
	}
	_ = fod.SetTitle("选择要处理的文件")
	_ = fod.SetFileTypes([]win.COMDLG_FILTERSPEC{
		{Name: "所有文件", Spec: "*.*"},
	})
	_ = fod.SetOptions(co.FOS_FORCEFILESYSTEM | co.FOS_FILEMUSTEXIST | co.FOS_ALLOWMULTISELECT)
	if ok, _ := fod.Show(hwndOwner); !ok {
		return nil
	}
	results, err := fod.GetResults(rel)
	if err != nil || results == nil {
		return nil
	}
	cnt, _ := results.GetCount()
	out := make([]string, 0, cnt)
	for i := 0; i < cnt; i++ {
		item, _ := results.GetItemAt(rel, i)
		if item == nil {
			continue
		}
		path, _ := item.GetDisplayName(co.SIGDN_FILESYSPATH)
		if path != "" {
			out = append(out, path)
		}
	}
	return out
}

func pickFolder(hwndOwner win.HWND, title string) string {
	rel := win.NewOleReleaser()
	defer rel.Release()
	var fod *win.IFileOpenDialog
	if err := win.CoCreateInstance(rel, &co.CLSID_FileOpenDialog, nil,
		co.CLSCTX_INPROC_SERVER, &fod); err != nil {
		return ""
	}
	_ = fod.SetTitle(title)
	_ = fod.SetOptions(co.FOS_PICKFOLDERS | co.FOS_FORCEFILESYSTEM)
	if ok, _ := fod.Show(hwndOwner); !ok {
		return ""
	}
	result, err := fod.GetResult(rel)
	if err != nil || result == nil {
		return ""
	}
	path, _ := result.GetDisplayName(co.SIGDN_FILESYSPATH)
	return path
}

// Ctrl 是否按下 (GetAsyncKeyState 与线程无关)
func ctrlDown() bool {
	return win.GetAsyncKeyState(co.VK_CONTROL)&0x8000 != 0
}

// ---------- 右键菜单启动: 单实例转发 ----------
//
// 右键菜单每次调用都会启动一个新进程。第一个进程成为主窗口后把自己的窗口句柄写到
// primary.hwnd; 之后的进程通过 WM_COPYDATA 把「模式 + 路径」转交给主窗口后直接退出,
// 这样连续右键多个文件也只会有一个窗口。

const launchMagic = "LTC1"

func primaryHwndFile() string {
	dir := os.Getenv("LOCALAPPDATA")
	if dir == "" {
		dir = os.TempDir()
	}
	dir = filepath.Join(dir, "LanTianFileCipher")
	_ = os.MkdirAll(dir, 0o755)
	return filepath.Join(dir, "primary.hwnd")
}

func hwndString(h uintptr) string {
	return strconv.FormatUint(uint64(h), 10)
}

// writePrimaryHwnd 记录主窗口句柄, 供后续右键请求转发
func (a *app) writePrimaryHwnd() {
	if a.hwnd == 0 {
		return
	}
	_ = os.WriteFile(primaryHwndFile(), []byte(hwndString(uintptr(a.hwnd))), 0o644)
}

// removePrimaryHwndFile 退出时清掉自己写的句柄文件(不误删新实例的)
func (a *app) removePrimaryHwndFile() {
	f := primaryHwndFile()
	if b, err := os.ReadFile(f); err == nil && strings.TrimSpace(string(b)) == hwndString(uintptr(a.hwnd)) {
		_ = os.Remove(f)
	}
}

// parseLaunchPayload 解析 "LTC1|e或d或a|路径"
func parseLaunchPayload(s string) (int, string, bool) {
	parts := strings.SplitN(s, "|", 3)
	if len(parts) != 3 || parts[0] != launchMagic || parts[2] == "" {
		return modeAuto, "", false
	}
	switch parts[1] {
	case "e":
		return modeEnc, parts[2], true
	case "d":
		return modeDec, parts[2], true
	}
	return modeAuto, parts[2], true
}

// tryForwardToRunning 把右键菜单请求转交给已打开的主窗口; 成功返回 true
func tryForwardToRunning(mode int, paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	b, err := os.ReadFile(primaryHwndFile())
	if err != nil {
		return false
	}
	hv, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || hv == 0 {
		return false
	}
	flag := "a"
	if mode == modeEnc {
		flag = "e"
	} else if mode == modeDec {
		flag = "d"
	}
	for _, p := range paths {
		payload := []byte(launchMagic + "|" + flag + "|" + p)
		cds := win.COPYDATASTRUCT{
			CbData: uint32(len(payload)),
			LpData: uintptr(unsafe.Pointer(&payload[0])),
		}
		var res uintptr
		r, _, _ := procSendMessageTimeoutW.Call(uintptr(hv), uintptr(co.WM_COPYDATA), 0,
			uintptr(unsafe.Pointer(&cds)), 0x0002 /* SMTO_ABORTIFHUNG */, 1500, uintptr(unsafe.Pointer(&res)))
		runtime.KeepAlive(payload)
		if r == 0 || res == 0 {
			return false
		}
	}
	return true
}

// bringToFront 把主窗口恢复并提到最前 (右键菜单转发来请求时)
func (a *app) bringToFront() {
	if a.hwnd == 0 {
		return
	}
	_, _, _ = procShowWindow.Call(uintptr(a.hwnd), 9) // SW_RESTORE = 9
	_, _, _ = procSetForegroundWindow.Call(uintptr(a.hwnd))
	a.invalidate()
}

// applyLaunch 把一次启动请求并入列表, 并设置预选模式
func (a *app) applyLaunch(mode int, paths []string) {
	if len(paths) == 0 {
		return
	}
	a.ingestEx(paths, "添加", true)
	if mode == modeEnc || mode == modeDec {
		a.forcedMode = mode
	}
	a.bringToFront()
}

// ---------- 资源管理器右键菜单 (仅写入当前用户 HKCU, 无需管理员) ----------

const ctxMenuKey = "LanTianFileCipher"

type ctxMenuItem struct {
	key   string
	label string
	flag  string
}

var procRegDeleteTreeW = syscall.NewLazyDLL("advapi32.dll").NewProc("RegDeleteTreeW")

// regDeleteTreeHKCU 递归删除 HKCU 下的某键(含所有子键); 键不存在不算错
func regDeleteTreeHKCU(path string) error {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	r, _, _ := procRegDeleteTreeW.Call(uintptr(registry.CURRENT_USER), uintptr(unsafe.Pointer(p)))
	if r == 0 || syscall.Errno(r) == syscall.ERROR_FILE_NOT_FOUND {
		return nil
	}
	return syscall.Errno(r)
}

// registerCtxMenu 在 HKCU\Software\Classes\<base>\shell 下注册「蓝天文件加密解密」子菜单
// base: "*" 表示所有文件; "Directory" 表示文件夹
func registerCtxMenu(base, exe string, withDecrypt bool) error {
	root := `Software\Classes\` + base + `\shell\` + ctxMenuKey
	_ = regDeleteTreeHKCU(root) // 先清掉旧的, 保证路径最新
	k, _, err := registry.CreateKey(registry.CURRENT_USER, root, registry.WRITE)
	if err != nil {
		return err
	}
	_ = k.SetStringValue("MUIVerb", AppName)
	_ = k.SetStringValue("Icon", exe+",0")
	_ = k.SetStringValue("SubCommands", "")
	k.Close()

	items := []ctxMenuItem{{"01encrypt", "加密", "--encrypt"}}
	if withDecrypt {
		items = append(items, ctxMenuItem{"02decrypt", "解密", "--decrypt"})
	}
	for _, it := range items {
		sk, _, err := registry.CreateKey(registry.CURRENT_USER, root+`\shell\`+it.key, registry.WRITE)
		if err != nil {
			return err
		}
		_ = sk.SetStringValue("MUIVerb", it.label)
		_ = sk.SetStringValue("Icon", exe+",0")
		sk.Close()
		ck, _, err := registry.CreateKey(registry.CURRENT_USER, root+`\shell\`+it.key+`\command`, registry.WRITE)
		if err != nil {
			return err
		}
		_ = ck.SetStringValue("", fmt.Sprintf(`"%s" %s "%%1"`, exe, it.flag))
		ck.Close()
	}
	return nil
}

func installContextMenu() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if p, e := filepath.EvalSymlinks(exe); e == nil {
		exe = p
	}
	if abs, e := filepath.Abs(exe); e == nil {
		exe = abs
	}
	if err := registerCtxMenu(`*`, exe, true); err != nil {
		return err
	}
	return registerCtxMenu(`Directory`, exe, false) // 文件夹只提供「加密」
}

func uninstallContextMenu() error {
	var firstErr error
	for _, base := range []string{`*`, `Directory`} {
		root := `Software\Classes\` + base + `\shell\` + ctxMenuKey
		if err := regDeleteTreeHKCU(root); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// handleMenuCommand 处理 --install-menu / --uninstall-menu
func handleMenuCommand(cmd string) error {
	quiet := os.Getenv("FILECIPHER_NOMSG") != ""
	var err error
	var okMsg string
	if cmd == "--install-menu" {
		err = installContextMenu()
		okMsg = "已添加到右键菜单。\n\n在资源管理器里右键文件或文件夹，选择「" + AppName + "」→「加密 / 解密」即可。\n（Windows 11 需先点「显示更多选项」）"
	} else {
		err = uninstallContextMenu()
		okMsg = "已从右键菜单移除。"
	}
	if quiet {
		return err
	}
	if err != nil {
		_, _ = win.HWND(0).MessageBox("操作失败："+err.Error(), AppName, co.MB_OK|co.MB_ICONERROR)
		return err
	}
	_, _ = win.HWND(0).MessageBox(okMsg, AppName, co.MB_OK|co.MB_ICONINFORMATION)
	return nil
}
