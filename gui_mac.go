//go:build darwin

// gui_mac.go — 蓝天文件加密解密 macOS 图形界面 (Fyne v2, v2.6 现代主题)
//
// 与 Windows 版 (gui.go, windigo + GDI+ 自绘) 共享同一份加密核心 core.go 与
// 同一套视觉语言: 浅灰蓝背景 + 白色圆角卡片 + 蓝色主按钮 + 胶囊状态徽章。
// 同一份 .fcp 文件可在 macOS / Windows 之间互相解密, 格式完全兼容。
// v2.5: 支持文件夹(打包后按 .fcp 加密/还原); 右键菜单仅 Windows 版提供。
// v2.6: 支持从剪贴板粘贴文件/文件夹地址 (「粘贴地址」按钮)。

package main

import (
	_ "embed"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

//go:embed icon.png
var iconPNG []byte

const (
	macW = 920
	macH = 700
)

// ---------- 配色 (与 Windows 版一致) ----------

var (
	mBg        = color.NRGBA{0xF3, 0xF5, 0xFA, 0xFF}
	mCard      = color.NRGBA{0xFF, 0xFF, 0xFF, 0xFF}
	mBorder    = color.NRGBA{0xE4, 0xE9, 0xF2, 0xFF}
	mBorder2   = color.NRGBA{0xCB, 0xD5, 0xE1, 0xFF}
	mText      = color.NRGBA{0x0F, 0x17, 0x2A, 0xFF}
	mText2     = color.NRGBA{0x64, 0x74, 0x8B, 0xFF}
	mText3     = color.NRGBA{0x94, 0xA3, 0xB8, 0xFF}
	mPrimary   = color.NRGBA{0x25, 0x63, 0xEB, 0xFF}
	mPrimSoft  = color.NRGBA{0xEF, 0xF6, 0xFF, 0xFF}
	mSuccess   = color.NRGBA{0x05, 0x96, 0x69, 0xFF}
	mSuccSoft  = color.NRGBA{0xEC, 0xFD, 0xF5, 0xFF}
	mDanger    = color.NRGBA{0xDC, 0x26, 0x26, 0xFF}
	mDangerSft = color.NRGBA{0xFE, 0xF2, 0xF2, 0xFF}
	mWarn      = color.NRGBA{0xB4, 0x53, 0x09, 0xFF}
	mWarnSoft  = color.NRGBA{0xFF, 0xFB, 0xEB, 0xFF}
	mSeg       = color.NRGBA{0xEE, 0xF2, 0xF7, 0xFF}
	mHover     = color.NRGBA{0x0F, 0x17, 0x2A, 0x14}
	mPressed   = color.NRGBA{0x0F, 0x17, 0x2A, 0x28}
	mClear     = color.NRGBA{0, 0, 0, 0}
)

// ---------- 自定义主题 ----------

type fcTheme struct{ fyne.Theme }

func (t *fcTheme) Color(n fyne.ThemeColorName, _ fyne.ThemeVariant) color.Color {
	switch n {
	case theme.ColorNameBackground:
		return mBg
	case theme.ColorNameForeground:
		return mText
	case theme.ColorNameButton:
		return mCard
	case theme.ColorNameDisabledButton:
		return color.NRGBA{0xF1, 0xF5, 0xF9, 0xFF}
	case theme.ColorNameDisabled:
		return mText3
	case theme.ColorNamePrimary:
		return mPrimary
	case theme.ColorNameForegroundOnPrimary:
		return mCard
	case theme.ColorNameInputBackground:
		return mCard
	case theme.ColorNameInputBorder:
		return mBorder2
	case theme.ColorNameSeparator:
		return mBorder
	case theme.ColorNamePlaceHolder:
		return mText3
	case theme.ColorNameHover:
		return mHover
	case theme.ColorNamePressed:
		return mPressed
	case theme.ColorNameFocus:
		return color.NRGBA{0x25, 0x63, 0xEB, 0x40}
	case theme.ColorNameSelection:
		return color.NRGBA{0xBF, 0xDB, 0xFE, 0xFF}
	case theme.ColorNameScrollBar:
		return mBorder2
	case theme.ColorNameScrollBarBackground:
		return mClear
	case theme.ColorNameSuccess:
		return mSuccess
	case theme.ColorNameError:
		return mDanger
	case theme.ColorNameWarning:
		return color.NRGBA{0xD9, 0x77, 0x06, 0xFF}
	case theme.ColorNameForegroundOnSuccess, theme.ColorNameForegroundOnError, theme.ColorNameForegroundOnWarning:
		return mCard
	case theme.ColorNameOverlayBackground:
		return color.NRGBA{0x0F, 0x17, 0x2A, 0x80}
	case theme.ColorNameMenuBackground:
		return mCard
	case theme.ColorNameHeaderBackground:
		return mBg
	case theme.ColorNameHyperlink:
		return mPrimary
	case theme.ColorNameShadow:
		return color.NRGBA{0x0F, 0x17, 0x2A, 0x30}
	}
	return t.Theme.Color(n, theme.VariantLight)
}

func (t *fcTheme) Size(n fyne.ThemeSizeName) float32 {
	switch n {
	case theme.SizeNameText:
		return 14
	case theme.SizeNameCaptionText:
		return 11
	case theme.SizeNameHeadingText:
		return 20
	case theme.SizeNameSubHeadingText:
		return 16
	case theme.SizeNamePadding:
		return 6
	case theme.SizeNameInnerPadding:
		return 10
	case theme.SizeNameInputRadius:
		return 10
	case theme.SizeNameSelectionRadius:
		return 8
	case theme.SizeNameInputBorder:
		return 1
	case theme.SizeNameScrollBar:
		return 6
	case theme.SizeNameScrollBarSmall:
		return 3
	case theme.SizeNameInlineIcon:
		return 18
	}
	return t.Theme.Size(n)
}

// ---------- 矢量图标 (SVG 资源) ----------

const svgLogo = `<svg xmlns="http://www.w3.org/2000/svg" width="48" height="48" viewBox="0 0 48 48">
<rect x="1" y="1" width="46" height="46" rx="12" fill="#2563EB"/>
<path d="M17 22v-4a7 7 0 0 1 14 0v4" fill="none" stroke="#FFFFFF" stroke-width="3.2" stroke-linecap="round"/>
<rect x="13.5" y="21" width="21" height="16" rx="4" fill="#FFFFFF"/>
<circle cx="24" cy="28" r="2.6" fill="#2563EB"/>
<rect x="22.4" y="28.5" width="3.2" height="6" rx="1.6" fill="#2563EB"/>
</svg>`

const svgUpload = `<svg xmlns="http://www.w3.org/2000/svg" width="28" height="28" viewBox="0 0 28 28">
<path d="M14 4v13" stroke="#2563EB" stroke-width="2.6" stroke-linecap="round"/>
<path d="M8.5 9.5 14 4l5.5 5.5" fill="none" stroke="#2563EB" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round"/>
<path d="M5 19v3a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-3" fill="none" stroke="#2563EB" stroke-width="2.6" stroke-linecap="round"/>
</svg>`

const svgLockGreen = `<svg xmlns="http://www.w3.org/2000/svg" width="20" height="20" viewBox="0 0 20 20">
<path d="M6.5 9V7a3.5 3.5 0 0 1 7 0v2" fill="none" stroke="#059669" stroke-width="2" stroke-linecap="round"/>
<rect x="4" y="9" width="12" height="9" rx="2.5" fill="#059669"/>
</svg>`

const svgFileGray = `<svg xmlns="http://www.w3.org/2000/svg" width="20" height="20" viewBox="0 0 20 20">
<path d="M5 2.5h6.5L15.5 6.5v11a1.5 1.5 0 0 1-1.5 1.5H5A1.5 1.5 0 0 1 3.5 17.5V4A1.5 1.5 0 0 1 5 2.5z" fill="#64748B"/>
<rect x="6" y="10" width="7" height="1.6" rx="0.8" fill="#FFFFFF"/>
<rect x="6" y="13" width="5" height="1.6" rx="0.8" fill="#FFFFFF"/>
</svg>`

const svgFolderBlue = `<svg xmlns="http://www.w3.org/2000/svg" width="20" height="20" viewBox="0 0 20 20">
<path d="M2.5 5.5A1.5 1.5 0 0 1 4 4h3.6a1.5 1.5 0 0 1 1.06.44l1.1 1.1H16A1.5 1.5 0 0 1 17.5 7v7.5A1.5 1.5 0 0 1 16 16H4a1.5 1.5 0 0 1-1.5-1.5v-9z" fill="#2563EB"/>
</svg>`

var (
	resLogoSVG   = fyne.NewStaticResource("logo.svg", []byte(svgLogo))
	resUploadSVG = fyne.NewStaticResource("upload.svg", []byte(svgUpload))
	resLockSVG   = fyne.NewStaticResource("lock.svg", []byte(svgLockGreen))
	resFileSVG   = fyne.NewStaticResource("file.svg", []byte(svgFileGray))
	resFolderSVG = fyne.NewStaticResource("folder.svg", []byte(svgFolderBlue))
	resIconPNG   = fyne.NewStaticResource("icon.png", iconPNG)
)

// ---------- 小工具 ----------

// mt 单行文本 (可指定颜色/字号/加粗)
func mt(s string, size float32, col color.Color, bold bool) *canvas.Text {
	return &canvas.Text{Text: s, Color: col, TextSize: size, TextStyle: fyne.TextStyle{Bold: bold}, Alignment: fyne.TextAlignLeading}
}

// mtc 水平居中文本
func mtc(s string, size float32, col color.Color, bold bool) *canvas.Text {
	t := mt(s, size, col, bold)
	t.Alignment = fyne.TextAlignCenter
	return t
}

// mr 圆角矩形
func mr(fill, stroke color.Color, radius float32) *canvas.Rectangle {
	return &canvas.Rectangle{FillColor: fill, StrokeColor: stroke, StrokeWidth: 1, CornerRadius: radius}
}

// mfix 固定尺寸容器
func mfix(w, h float32, obj fyne.CanvasObject) *fyne.Container {
	return container.New(layout.NewGridWrapLayout(fyne.NewSize(w, h)), obj)
}

// mpad 自定义内边距
func mpad(top, bottom, left, right float32, obj fyne.CanvasObject) *fyne.Container {
	return container.New(layout.NewCustomPaddedLayout(top, bottom, left, right), obj)
}

// mcenter 固定单元格内居中
func mcenter(w, h float32, obj fyne.CanvasObject) *fyne.Container {
	return mfix(w, h, container.NewCenter(obj))
}

// mBtn 按钮 (primary=true 为蓝底主按钮)
func mBtn(label string, primary bool, fn func()) *widget.Button {
	b := widget.NewButton(label, fn)
	if primary {
		b.Importance = widget.HighImportance
	} else {
		b.Importance = widget.MediumImportance
	}
	return b
}

// mPill 胶囊徽章
func mPill(text string, bg, fg color.Color) fyne.CanvasObject {
	return container.NewStack(mr(bg, mClear, 11), mpad(3, 3, 9, 9, mtc(text, 11, fg, true)))
}

// macBadge 语义类型 -> 配色与图标
func macBadge(kind string) (bg, fg color.Color, glyph string) {
	switch kind {
	case "lock":
		return mSuccSoft, mSuccess, "lock"
	case "pdf":
		return color.NRGBA{0xFE, 0xE2, 0xE2, 0xFF}, color.NRGBA{0xDC, 0x26, 0x26, 0xFF}, ""
	case "doc":
		return color.NRGBA{0xDB, 0xEA, 0xFE, 0xFF}, mPrimary, ""
	case "xls":
		return color.NRGBA{0xD1, 0xFA, 0xE5, 0xFF}, mSuccess, ""
	case "ppt":
		return color.NRGBA{0xFF, 0xED, 0xD5, 0xFF}, color.NRGBA{0xEA, 0x58, 0x0C, 0xFF}, ""
	case "zip":
		return color.NRGBA{0xFE, 0xF3, 0xC7, 0xFF}, color.NRGBA{0xD9, 0x77, 0x06, 0xFF}, ""
	case "img":
		return color.NRGBA{0xF3, 0xE8, 0xFF, 0xFF}, color.NRGBA{0x93, 0x33, 0xEA, 0xFF}, ""
	case "txt":
		return color.NRGBA{0xE2, 0xE8, 0xF0, 0xFF}, color.NRGBA{0x47, 0x55, 0x69, 0xFF}, ""
	case "vid":
		return color.NRGBA{0xE0, 0xE7, 0xFF, 0xFF}, color.NRGBA{0x4F, 0x46, 0xE5, 0xFF}, ""
	case "aud":
		return color.NRGBA{0xFC, 0xE7, 0xF3, 0xFF}, color.NRGBA{0xDB, 0x27, 0x77, 0xFF}, ""
	case "exe":
		return color.NRGBA{0xE2, 0xE8, 0xF0, 0xFF}, color.NRGBA{0x33, 0x41, 0x55, 0xFF}, ""
	case "dir":
		return mPrimSoft, mPrimary, "folder"
	default:
		return mSeg, mText2, "file"
	}
}

// shortenPath 过长路径中间省略 (保留头尾)
func shortenPath(p string, maxLen int) string {
	r := []rune(p)
	if len(r) <= maxLen {
		return p
	}
	head := maxLen/2 - 2
	tail := maxLen - head - 1
	return string(r[:head]) + "…" + string(r[len(r)-tail:])
}

// ---------- 界面状态 ----------

type macUI struct {
	win fyne.Window

	files  []string
	states []int8 // 0 待处理 1 成功 2 失败
	ops    []bool // 最近一次运行的操作 (true=加密)

	edtPw, edtPw2, edtOut   *widget.Entry
	chkShow                 *widget.Check
	btnSame, btnCustom      *widget.Button
	btnBrowse               *widget.Button
	btnEnc, btnDec, btnAuto *widget.Button
	pb                      *widget.ProgressBar

	statusText *canvas.Text
	statusKind int
	status     string
	progRow    *fyne.Container
	progPct    *canvas.Text

	customOut bool
	busy      atomic.Bool
	showProg  bool
	progErr   bool
}

// ---------- 根布局 ----------

func (m *macUI) rebuild() {
	m.win.SetContent(m.buildRoot())
}

func (m *macUI) buildRoot() fyne.CanvasObject {
	col := container.NewVBox(
		mpad(0, 6, 0, 0, m.buildHeader()),
		mpad(0, 4, 0, 0, m.buildFilesCard()),
		mpad(0, 10, 0, 0, m.buildSettingsCard()),
		m.buildFooter(),
	)
	content := container.New(layout.NewCustomPaddedLayout(16, 12, 24, 24), col)
	return container.NewStack(mr(mBg, mClear, 0), content)
}

func (m *macUI) buildHeader() fyne.CanvasObject {
	logo := mfix(40, 40, container.NewStack(
		mr(mPrimary, mClear, 11),
		container.NewCenter(mfix(28, 28, canvas.NewImageFromResource(resLogoSVG))),
	))
	titleRow := container.NewHBox(
		mfix(186, 28, mt(AppName, 20, mText, true)),
		mcenter(46, 28, mPill(UIVersion, mSeg, mText2)),
	)
	sub := mt("快速、安全、离线的文件加密工具 · AES-256-GCM", 12, mText2, false)
	left := container.NewHBox(logo, mpad(0, 0, 8, 0, container.NewVBox(titleRow, sub)))
	help := mBtn("使用说明", false, m.onHelp)
	return container.NewHBox(left, layout.NewSpacer(), mcenter(108, 40, help))
}

func (m *macUI) buildFilesCard() fyne.CanvasObject {
	var body fyne.CanvasObject
	if len(m.files) == 0 {
		body = m.buildEmptyState()
	} else {
		body = m.buildListState()
	}
	return mfix(macW-48, 308, container.NewStack(mr(mCard, mBorder, 14), mpad(12, 10, 14, 14, body)))
}

func (m *macUI) buildEmptyState() fyne.CanvasObject {
	icon := mfix(68, 68, container.NewStack(
		mr(mPrimSoft, mClear, 34),
		container.NewCenter(mfix(28, 28, canvas.NewImageFromResource(resUploadSVG))),
	))
	btn := mBtn("选择文件", true, m.onAdd)
	btnDir := mBtn("选择文件夹", false, m.onAddFolder)
	btnPaste := mBtn("粘贴地址", false, m.onPaste)
	return container.NewVBox(
		layout.NewSpacer(),
		container.NewCenter(icon),
		mcenter(700, 28, mtc("拖入文件或文件夹，或点击选择", 16, mText, true)),
		mcenter(700, 20, mtc("支持一次拖入多个文件 / 文件夹 · 也可复制文件或文件夹地址后点「粘贴地址」", 12, mText2, false)),
		container.NewCenter(container.NewHBox(mfix(130, 42, btn), mfix(140, 42, btnDir), mfix(130, 42, btnPaste))),
		layout.NewSpacer(),
	)
}

func (m *macUI) buildListState() fyne.CanvasObject {
	addBtn := widget.NewButton("添加文件", m.onAdd)
	addBtn.Importance = widget.LowImportance
	addDirBtn := widget.NewButton("添加文件夹", m.onAddFolder)
	addDirBtn.Importance = widget.LowImportance
	pasteBtn := widget.NewButton("粘贴地址", m.onPaste)
	pasteBtn.Importance = widget.LowImportance
	clrBtn := widget.NewButton("清空", m.clearFiles)
	clrBtn.Importance = widget.LowImportance
	if m.busy.Load() {
		addBtn.Disable()
		addDirBtn.Disable()
		pasteBtn.Disable()
		clrBtn.Disable()
	}
	head := container.NewHBox(
		mcenter(92, 32, mt("待处理", 14, mText, true)),
		mcenter(54, 32, mPill(fmt.Sprintf("%d 项", len(m.files)), mPrimSoft, mPrimary)),
		layout.NewSpacer(),
		mfix(84, 32, addBtn),
		mfix(96, 32, addDirBtn),
		mfix(96, 32, pasteBtn),
		mfix(64, 32, clrBtn),
	)
	rows := container.NewVBox()
	for i, f := range m.files {
		rows.Add(m.fileRow(i, f))
	}
	scroll := container.NewVScroll(rows)
	return container.NewBorder(container.NewVBox(head, widget.NewSeparator()), nil, nil, nil, scroll)
}

func (m *macUI) fileRow(i int, path string) fyne.CanvasObject {
	name := filepath.Base(path)
	dir := shortenPath(filepath.Dir(path), 60)
	var size int64
	isDir := false
	if fi, err := os.Stat(path); err == nil {
		isDir = fi.IsDir()
		size = fi.Size()
	}
	bi := fileBadge(name, isDir)
	tbg, tfg, glyph := macBadge(bi.Kind)
	var tileBody fyne.CanvasObject
	switch {
	case bi.Label != "":
		tileBody = container.NewCenter(mtc(bi.Label, 10, tfg, true))
	case glyph == "lock":
		tileBody = container.NewCenter(mfix(18, 18, canvas.NewImageFromResource(resLockSVG)))
	case glyph == "folder":
		tileBody = container.NewCenter(mfix(18, 18, canvas.NewImageFromResource(resFolderSVG)))
	default:
		tileBody = container.NewCenter(mfix(18, 18, canvas.NewImageFromResource(resFileSVG)))
	}
	tile := mfix(36, 36, container.NewStack(mr(tbg, mClear, 9), tileBody))

	nameLbl := widget.NewLabelWithStyle(name, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	nameLbl.Truncation = fyne.TextTruncateEllipsis
	dirLbl := mt(dir, 11, mText3, false)
	mid := container.NewVBox(nameLbl, dirLbl)

	sizeText := humanSize(size)
	if isDir {
		sizeText = "文件夹"
	}
	sizeT := mt(sizeText, 11, mText2, false)
	sizeT.Alignment = fyne.TextAlignTrailing

	idx := i
	rm := widget.NewButtonWithIcon("", theme.CancelIcon(), func() { m.removeAt(idx) })
	rm.Importance = widget.LowImportance
	if m.busy.Load() {
		rm.Disable()
	}

	badge := m.rowBadge(idx, bi)
	right := container.NewHBox(mcenter(76, 40, badge), mcenter(62, 40, sizeT), mcenter(34, 40, rm))
	left := mcenter(46, 40, tile)
	return container.NewStack(mr(mClear, mClear, 10), mpad(4, 4, 10, 6, container.NewBorder(nil, nil, left, right, mid)))
}

func (m *macUI) rowBadge(i int, bi fileBadgeInfo) fyne.CanvasObject {
	enc := bi.Kind != "lock"
	if m.ops != nil && i < len(m.ops) && i < len(m.states) && m.states[i] != 0 {
		enc = m.ops[i]
	}
	if i < len(m.states) {
		switch m.states[i] {
		case 1:
			if enc {
				return mPill("已加密", mSuccSoft, mSuccess)
			}
			return mPill("已解密", mSuccSoft, mSuccess)
		case 2:
			return mPill("失败", mDangerSft, mDanger)
		}
	}
	if enc {
		return mPill("将加密", mPrimSoft, mPrimary)
	}
	return mPill("将解密", mSuccSoft, mSuccess)
}

func (m *macUI) buildSettingsCard() fyne.CanvasObject {
	row1 := container.NewHBox(
		mcenter(40, 40, mt("密码", 13, mText2, false)),
		mfix(352, 40, m.edtPw),
		mcenter(68, 40, mt("确认密码", 13, mText2, false)),
		mfix(340, 40, m.edtPw2),
	)
	row2 := m.buildOutRow()
	row3 := container.NewHBox(
		mcenter(100, 26, m.chkShow),
		layout.NewSpacer(),
		mcenter(360, 26, mt("密码一旦遗忘将无法找回，请务必牢记。", 12, mWarn, false)),
	)
	col := container.NewVBox(row1, mpad(2, 0, 0, 0, row2), mpad(4, 0, 0, 0, row3))
	return mfix(macW-48, 160, container.NewStack(mr(mCard, mBorder, 14), mpad(12, 10, 16, 16, col)))
}

func (m *macUI) buildOutRow() fyne.CanvasObject {
	m.btnSame = mBtn("与源文件同目录", false, func() { m.setCustomOut(false) })
	m.btnCustom = mBtn("指定目录", false, func() { m.setCustomOut(true) })
	if m.customOut {
		m.btnSame.Importance = widget.LowImportance
		m.btnCustom.Importance = widget.HighImportance
	} else {
		m.btnSame.Importance = widget.HighImportance
		m.btnCustom.Importance = widget.LowImportance
	}
	if m.busy.Load() {
		m.btnSame.Disable()
		m.btnCustom.Disable()
	}
	left := container.NewHBox(
		mcenter(64, 40, mt("输出位置", 13, mText2, false)),
		mfix(138, 40, m.btnSame),
		mfix(92, 40, m.btnCustom),
	)
	var right fyne.CanvasObject
	if m.customOut {
		m.btnBrowse = mBtn("浏览…", false, m.onBrowse)
		if m.busy.Load() {
			m.btnBrowse.Disable()
		}
		right = container.NewHBox(mfix(424, 40, m.edtOut), mfix(84, 40, m.btnBrowse))
	} else {
		right = mcenter(520, 40, mt("加密生成「原名.fcp」 · 解密还原原文件 / 文件夹", 12, mText3, false))
	}
	return container.NewHBox(left, mpad(0, 0, 8, 0, right))
}

func (m *macUI) buildFooter() fyne.CanvasObject {
	statCol := mText2
	switch m.statusKind {
	case skRun:
		statCol = mText
	case skOK:
		statCol = mSuccess
	case skErr:
		statCol = mDanger
	}
	m.statusText = mt(m.status, 13, statCol, false)
	statusRow := container.NewHBox(mcenter(520, 26, m.statusText), layout.NewSpacer())

	m.progPct = mt("0%", 12, mText2, true)
	m.progPct.Alignment = fyne.TextAlignTrailing
	m.pb = widget.NewProgressBar()
	m.pb.Min = 0
	m.pb.Max = 100
	m.progRow = container.NewHBox(mcenter(46, 22, m.progPct), mfix(240, 12, m.pb))
	if !m.showProg {
		m.progRow.Hide()
	}
	top := container.NewBorder(nil, nil, nil, m.progRow, statusRow)

	hint := mt("提示：混合拖入时，「智能处理」会自动加密普通文件、解密 .fcp 文件", 12, mText3, false)
	m.btnEnc = mBtn("仅加密", false, func() { m.start(modeEnc) })
	m.btnDec = mBtn("仅解密", false, func() { m.start(modeDec) })
	m.btnAuto = mBtn("智能处理", true, func() { m.start(modeAuto) })
	if m.busy.Load() {
		m.btnEnc.Disable()
		m.btnDec.Disable()
		m.btnAuto.Disable()
	}
	btns := container.NewHBox(layout.NewSpacer(), mfix(110, 46, m.btnEnc), mfix(110, 46, m.btnDec), mfix(172, 46, m.btnAuto))
	bottom := container.NewBorder(nil, nil, mcenter(460, 46, hint), btns)
	return container.NewVBox(top, mpad(4, 0, 0, 0, bottom))
}

// ---------- 文件入口 ----------

func (m *macUI) onAdd() {
	if m.busy.Load() {
		return
	}
	d := dialog.NewFileOpen(func(r fyne.URIReadCloser, err error) {
		if err != nil || r == nil {
			return
		}
		defer r.Close()
		m.ingestPaths([]string{r.URI().Path()}, "添加")
	}, m.win)
	d.SetTitleText("选择要处理的文件")
	d.Show()
}

func (m *macUI) onAddFolder() {
	if m.busy.Load() {
		return
	}
	d := dialog.NewFolderOpen(func(lu fyne.ListableURI, err error) {
		if err != nil || lu == nil {
			return
		}
		m.ingestPaths([]string{lu.Path()}, "添加")
	}, m.win)
	d.SetTitleText("选择要处理的文件夹")
	d.Show()
}

func (m *macUI) onPaste() {
	if m.busy.Load() {
		return
	}
	text := ""
	if cb := fyne.CurrentApp().Clipboard(); cb != nil {
		text = cb.Content()
	}
	paths := parsePathText(text)
	if len(paths) == 0 {
		m.statusKind = skIdle
		m.status = "剪贴板里没有可用的文件或文件夹地址：先在访达里拷贝文件夹（或复制路径）再点「粘贴地址」"
		m.rebuild()
		return
	}
	m.ingestPaths(paths, "粘贴")
}

func (m *macUI) onDrop(_ fyne.Position, uris []fyne.URI) {
	if m.busy.Load() {
		return
	}
	paths := make([]string, 0, len(uris))
	for _, u := range uris {
		if u.Scheme() != "file" {
			continue
		}
		p := u.Path()
		if _, err := os.Stat(p); err == nil {
			paths = append(paths, p)
		}
	}
	m.ingestPaths(paths, "拖入")
}

func (m *macUI) ingestPaths(paths []string, verb string) {
	added := 0
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		dup := false
		for _, e := range m.files {
			if e == p {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		m.files = append(m.files, p)
		m.states = append(m.states, 0)
		added++
	}
	if added == 0 {
		if len(paths) > 0 {
			m.statusKind = skIdle
			m.status = "已在列表中，未重复添加"
			m.rebuild()
		}
		return
	}
	m.ops = nil
	m.statusKind = skIdle
	m.status = fmt.Sprintf("已%s %d 项，共 %d 项待处理", verb, added, len(m.files))
	m.rebuild()
}

func (m *macUI) removeAt(i int) {
	if m.busy.Load() || i < 0 || i >= len(m.files) {
		return
	}
	m.files = append(m.files[:i], m.files[i+1:]...)
	if i < len(m.states) {
		m.states = append(m.states[:i], m.states[i+1:]...)
	}
	if len(m.files) == 0 {
		m.states = nil
		m.ops = nil
		m.statusKind = skIdle
		m.status = "就绪：拖入文件开始，密码默认 123"
	} else {
		m.statusKind = skIdle
		m.status = fmt.Sprintf("已移除，剩余 %d 项", len(m.files))
	}
	m.rebuild()
}

func (m *macUI) clearFiles() {
	if m.busy.Load() || len(m.files) == 0 {
		return
	}
	m.files = nil
	m.states = nil
	m.ops = nil
	m.showProg = false
	m.statusKind = skIdle
	m.status = "就绪：拖入文件开始，密码默认 123"
	m.rebuild()
}

func (m *macUI) onToggleShow(show bool) {
	m.edtPw.Password = !show
	m.edtPw.Refresh()
	m.edtPw2.Password = !show
	m.edtPw2.Refresh()
}

func (m *macUI) setCustomOut(custom bool) {
	if m.busy.Load() || m.customOut == custom {
		return
	}
	m.customOut = custom
	m.rebuild()
}

func (m *macUI) onBrowse() {
	if m.busy.Load() {
		return
	}
	d := dialog.NewFolderOpen(func(lu fyne.ListableURI, err error) {
		if err != nil || lu == nil {
			return
		}
		m.edtOut.SetText(lu.Path())
	}, m.win)
	d.SetTitleText("选择输出目录")
	d.Show()
}

func (m *macUI) onHelp() {
	box := container.NewVBox()
	for i, st := range HelpSteps {
		num := mPill(fmt.Sprintf("%d", i+1), mPrimSoft, mPrimary)
		titleRow := container.NewHBox(mcenter(32, 26, num), mfix(400, 26, mt(st.Title, 14, mText, true)))
		desc := widget.NewLabel(st.Desc)
		desc.Wrapping = fyne.TextWrapWord
		box.Add(titleRow)
		box.Add(mpad(0, 6, 38, 0, desc))
	}
	tips := container.NewStack(mr(mWarnSoft, mClear, 10), mpad(10, 10, 12, 12, container.NewVBox(
		mt("密码一旦遗忘无法找回，请务必牢记。", 12, mWarn, false),
		mt("Windows 与 Mac 的 .fcp 文件完全互通，可以互相加密、解密。", 12, mText2, false),
	)))
	box.Add(mpad(8, 0, 0, 0, tips))
	content := mfix(540, 430, container.NewVScroll(box))
	dialog.NewCustom("使用教程", "我知道了", content, m.win).Show()
}

// ---------- 处理 ----------

func (m *macUI) start(mode int) {
	if m.busy.Load() {
		return
	}
	if len(m.files) == 0 {
		dialog.ShowInformation("提示", "请先添加要处理的文件", m.win)
		return
	}
	files := append([]string(nil), m.files...)
	ops := buildOps(files, mode)
	needEnc := false
	for i, op := range ops {
		if op {
			needEnc = true
		} else if st, err := os.Stat(files[i]); err == nil && st.IsDir() {
			dialog.ShowInformation("提示", "文件夹只能加密，不能解密", m.win)
			return
		}
	}
	pw := m.edtPw.Text
	if pw == "" {
		dialog.ShowInformation("提示", "请输入密码", m.win)
		return
	}
	if needEnc { // 存在加密操作才校验确认密码 (纯解密更快捷)
		if m.edtPw2.Text == "" {
			dialog.ShowInformation("提示", "请再次输入密码确认", m.win)
			return
		}
		if pw != m.edtPw2.Text {
			dialog.ShowInformation("提示", "两次输入的密码不一致", m.win)
			return
		}
	}
	outdir := ""
	if m.customOut {
		outdir = strings.TrimSpace(m.edtOut.Text)
		if outdir == "" {
			dialog.ShowInformation("提示", "请选择输出目录，或切回「与源文件同目录」", m.win)
			return
		}
		if st, err := os.Stat(outdir); err != nil || !st.IsDir() {
			dialog.ShowInformation("提示", "输出目录不存在或不可用，请重新选择", m.win)
			return
		}
	}
	outs := make([]string, len(files))
	conflict := 0
	for i, f := range files {
		outs[i] = defaultOutpath(f, ops[i], outdir)
		if _, err := os.Stat(outs[i]); err == nil {
			conflict++
		}
	}
	if conflict > 0 {
		dialog.ShowConfirm("文件已存在",
			fmt.Sprintf("有 %d 个输出文件已存在，继续处理将覆盖它们。", conflict),
			func(ok bool) {
				if ok {
					m.launch(files, ops, outs, pw)
				} else {
					m.statusKind = skIdle
					m.status = "已取消"
					m.rebuild()
				}
			}, m.win)
		return
	}
	m.launch(files, ops, outs, pw)
}

func (m *macUI) launch(files []string, ops []bool, outs []string, pw string) {
	m.busy.Store(true)
	m.ops = ops
	m.states = make([]int8, len(files))
	m.showProg = true
	m.progErr = false
	m.statusKind = skRun
	encN, decN := 0, 0
	for _, op := range ops {
		if op {
			encN++
		} else {
			decN++
		}
	}
	if encN > 0 && decN > 0 {
		m.status = fmt.Sprintf("准备中… 自动识别：加密 %d 项 / 解密 %d 项", encN, decN)
	} else if encN > 0 {
		m.status = fmt.Sprintf("准备中… 加密 %d 项", encN)
	} else {
		m.status = fmt.Sprintf("准备中… 解密 %d 项", decN)
	}
	m.rebuild()
	go m.worker(files, ops, outs, pw)
}

func (m *macUI) applyProgress(pct int, label string) {
	if m.pb != nil {
		m.pb.SetValue(float64(pct))
	}
	if m.progPct != nil {
		m.progPct.Text = fmt.Sprintf("%d%%", pct)
		m.progPct.Refresh()
	}
	if m.statusText != nil {
		m.statusText.Text = fmt.Sprintf("%s  %d%%", label, pct)
		m.statusText.Refresh()
	}
}

func (m *macUI) worker(files []string, ops []bool, outs []string, pw string) {
	sizes := make([]int64, len(files))
	totalBytes := int64(0)
	for i, f := range files {
		sizes[i] = pathSize(f)
		totalBytes += sizes[i]
	}
	if totalBytes <= 0 {
		totalBytes = 1
	}
	doneBefore := int64(0)
	okN := 0
	var firstErr string
	lastPct := -1

	for i, f := range files {
		base := doneBefore
		name := filepath.Base(f)
		label := "正在加密：" + name
		if !ops[i] {
			label = "正在解密：" + name
		}
		progress := func(done, total int64) {
			pct := int((base + done) * 100 / totalBytes)
			if pct > 100 {
				pct = 100
			}
			if pct == lastPct {
				return
			}
			lastPct = pct
			pctCopy := pct
			fyne.Do(func() { m.applyProgress(pctCopy, label) })
		}
		var err error
		if ops[i] {
			err = encryptPath(f, outs[i], pw, progress)
		} else {
			err = decryptPath(f, outs[i], pw, progress)
		}
		if err != nil {
			m.states[i] = 2
			if firstErr == "" {
				firstErr = fmt.Sprintf("%s：%v", name, err)
			}
		} else {
			m.states[i] = 1
			okN++
		}
		doneBefore += sizes[i]
	}

	fyne.Do(func() {
		m.busy.Store(false)
		m.showProg = true
		if firstErr != "" {
			m.progErr = true
			m.statusKind = skErr
			m.status = fmt.Sprintf("完成：成功 %d 项，失败 %d 项", okN, len(files)-okN)
			m.rebuild()
			dialog.ShowError(fmt.Errorf("%s", firstErr), m.win)
		} else {
			m.progErr = false
			m.statusKind = skOK
			m.status = fmt.Sprintf("完成：成功处理 %d 项", okN)
			m.rebuild()
			dialog.ShowInformation("完成", fmt.Sprintf("成功处理 %d 项", okN), m.win)
		}
	})
}

// ---------- 入口 ----------

func runGUI() {
	a := app.NewWithID("com.kaixin88.filecipher")
	a.Settings().SetTheme(&fcTheme{Theme: theme.DefaultTheme()})
	a.SetIcon(resIconPNG)
	w := a.NewWindow(AppName)
	w.SetFixedSize(true)
	w.Resize(fyne.NewSize(macW, macH))
	w.CenterOnScreen()

	m := &macUI{
		win:        w,
		statusKind: skIdle,
		status:     "就绪：拖入文件开始，密码默认 123",
	}
	m.edtPw = widget.NewPasswordEntry()
	m.edtPw.SetText("123")
	m.edtPw2 = widget.NewPasswordEntry()
	m.edtPw2.SetText("123")
	m.edtOut = widget.NewEntry()
	m.edtOut.SetPlaceHolder("选择输出目录…")
	m.chkShow = widget.NewCheck("显示密码", m.onToggleShow)

	w.SetContent(m.buildRoot())
	w.SetOnDropped(m.onDrop)
	w.ShowAndRun()
}

// ---------- 仅 Windows 提供的功能 (macOS 占位) ----------

// tryForwardToRunning 单实例转发仅 Windows 右键菜单使用
func tryForwardToRunning(mode int, paths []string) bool { return false }

// handleMenuCommand 右键菜单安装/卸载仅 Windows 支持
func handleMenuCommand(cmd string) error {
	fmt.Println("右键菜单仅支持 Windows 版")
	return nil
}
