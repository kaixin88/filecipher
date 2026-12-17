//go:build windows

package main

// gdiplus.go — 纯 Go 调用系统 gdiplus.dll 的极简 2D 渲染封装 (无 CGO)。
//
// 为什么只用整数参数版函数: Go 的 syscall.SyscallN 在 x64 上只把参数放进
// 整数寄存器, 而 GDI+ 的浮点参数走 XMM 寄存器, 所以这里全部选用
// Gdip*I 整数变体 / 纯指针参数函数, 圆角用整数坐标的三次贝塞尔曲线构造。

import (
	"math"
	"syscall"
	"unsafe"

	"github.com/rodrigocfd/windigo/win"
)

type color uint32 // 0xAARRGGBB

func rgb(r, g, b uint32) color       { return color(0xFF000000 | r<<16 | g<<8 | b) }
func rgba(r, g, b, a uint32) color   { return color(a<<24 | r<<16 | g<<8 | b) }
func (c color) rgbRef() win.COLORREF { return win.COLORREF((uint32(c)&0xFF)<<16 | (uint32(c)&0xFF00) | (uint32(c)>>16)&0xFF) }

var (
	dllGdip      = syscall.NewLazyDLL("gdiplus.dll")
	gpToken      uintptr
	gpStartOnce  bool
	gpProcCache  = map[string]*syscall.LazyProc{}
	gpStartupInp struct {
		Version            uint32
		DebugEventCallback uintptr
		SuppressBGThread   int32
		SuppressCodecs     uint32
	}
)

func gpProc(name string) *syscall.LazyProc {
	if p, ok := gpProcCache[name]; ok {
		return p
	}
	lp := dllGdip.NewProc(name)
	if err := lp.Find(); err != nil {
		lp = nil
	}
	gpProcCache[name] = lp
	return lp
}

// gpCall 调用 GDI+ 平面 API; 函数不存在时静默返回 1 (失败), 不让程序崩溃
func gpCall(name string, args ...uintptr) uintptr {
	p := gpProc(name)
	if p == nil {
		return 1
	}
	r, _, _ := p.Call(args...)
	return r
}

func gpStart() {
	if gpStartOnce {
		return
	}
	gpStartOnce = true
	gpStartupInp.Version = 1
	gpCall("GdiplusStartup", uintptr(unsafe.Pointer(&gpToken)), uintptr(unsafe.Pointer(&gpStartupInp)), 0)
}

func gpShutdown() {
	if gpToken != 0 {
		gpCall("GdiplusShutdown", gpToken)
		gpToken = 0
	}
}

type gpLogFont struct {
	Height, Width, Escapement, Orientation, Weight int32
	Italic, Underline, StrikeOut                   uint8
	CharSet, OutPrecision, ClipPrecision, Quality  uint8
	PitchAndFamily                                 uint8
	FaceName                                       [32]uint16
}

type gpRectF struct{ X, Y, W, H float32 }
type gpPointI struct{ X, Y int32 }

type fontKey struct {
	name string
	px   int32
	bold bool
}

// canvas 是一块离屏画布 (内存 DC + GDI+ Graphics), 所有绘制方法使用逻辑像素,
// 内部按 scale (DPI/96) 放大到物理像素。
type canvas struct {
	hdc   win.HDC
	gfx   uintptr
	w, h  int32
	scale float32
	fonts map[fontKey]uintptr
}

func newCanvas(hdc win.HDC, w, h int32, scale float32) *canvas {
	c := &canvas{hdc: hdc, w: w, h: h, scale: scale, fonts: map[fontKey]uintptr{}}
	gpCall("GdipCreateFromHDC", uintptr(hdc), uintptr(unsafe.Pointer(&c.gfx)))
	if c.gfx != 0 {
		gpCall("GdipSetSmoothingMode", c.gfx, 4)      // AntiAlias
		gpCall("GdipSetTextRenderingHint", c.gfx, 5)  // ClearTypeGridFit
		gpCall("GdipSetPixelOffsetMode", c.gfx, 3)    // HighQuality
		gpCall("GdipSetInterpolationMode", c.gfx, 7)  // NearestNeighbor? 7=Bilinear ok
	}
	return c
}

func (c *canvas) free() {
	for _, f := range c.fonts {
		gpCall("GdipDeleteFont", f)
	}
	c.fonts = map[fontKey]uintptr{}
	if c.gfx != 0 {
		gpCall("GdipDeleteGraphics", c.gfx)
		c.gfx = 0
	}
}

func (c *canvas) S(v int32) int32 {
	return int32(math.Round(float64(v) * float64(c.scale)))
}

func (c *canvas) clear(col color) {
	if c.gfx == 0 {
		return
	}
	gpCall("GdipGraphicsClear", c.gfx, uintptr(col))
}

func (c *canvas) fillRect(x, y, w, h int32, col color) {
	if c.gfx == 0 || w <= 0 || h <= 0 {
		return
	}
	br := c.brush(col)
	if br != 0 {
		gpCall("GdipFillRectangleI", c.gfx, br, uintptr(c.S(x)), uintptr(c.S(y)), uintptr(c.S(w)), uintptr(c.S(h)))
		gpCall("GdipDeleteBrush", br)
	}
}

func (c *canvas) brush(col color) uintptr {
	var br uintptr
	if gpCall("GdipCreateSolidFill", uintptr(col), uintptr(unsafe.Pointer(&br))) != 0 {
		return 0
	}
	return br
}

// roundRectPath 用直线 + 三次贝塞尔 (kappa=0.5523) 构造圆角矩形路径
func (c *canvas) roundRectPath(x, y, w, h, r int32) uintptr {
	if r > w/2 {
		r = w / 2
	}
	if r > h/2 {
		r = h / 2
	}
	if r < 0 {
		r = 0
	}
	x, y, w, h = c.S(x), c.S(y), c.S(w), c.S(h)
	r = c.S(r)
	var path uintptr
	if gpCall("GdipCreatePath", 1, uintptr(unsafe.Pointer(&path))) != 0 {
		return 0
	}
	k := int32(math.Round(float64(r) * 0.5522847))
	line := func(x1, y1, x2, y2 int32) {
		gpCall("GdipAddPathLineI", path, uintptr(x1), uintptr(y1), uintptr(x2), uintptr(y2))
	}
	bez := func(x1, y1, cx1, cy1, cx2, cy2, x2, y2 int32) {
		gpCall("GdipAddPathBezierI", path, uintptr(x1), uintptr(y1), uintptr(cx1), uintptr(cy1), uintptr(cx2), uintptr(cy2), uintptr(x2), uintptr(y2))
	}
	line(x+r, y, x+w-r, y)
	bez(x+w-r, y, x+w-r+k, y, x+w, y+r-k, x+w, y+r)
	line(x+w, y+r, x+w, y+h-r)
	bez(x+w, y+h-r, x+w, y+h-r+k, x+w-r+k, y+h, x+w-r, y+h)
	line(x+w-r, y+h, x+r, y+h)
	bez(x+r, y+h, x+r-k, y+h, x, y+h-r+k, x, y+h-r)
	line(x, y+h-r, x, y+r)
	bez(x, y+r, x, y+r-k, x+r-k, y, x+r, y)
	gpCall("GdipClosePathFigure", path)
	return path
}

func (c *canvas) roundRect(x, y, w, h, r int32, col color) {
	if c.gfx == 0 || w <= 0 || h <= 0 {
		return
	}
	path := c.roundRectPath(x, y, w, h, r)
	if path == 0 {
		return
	}
	br := c.brush(col)
	if br != 0 {
		gpCall("GdipFillPath", c.gfx, br, path)
		gpCall("GdipDeleteBrush", br)
	}
	gpCall("GdipDeletePath", path)
}

// card 画 1px 描边的圆角卡片 (外圈 border 色 + 内圈 fill 色, 规避描边画笔的浮点参数)
func (c *canvas) card(x, y, w, h, r int32, fill, border color) {
	c.roundRect(x, y, w, h, r, border)
	c.roundRect(x+1, y+1, w-2, h-2, r-1, fill)
}

func (c *canvas) circle(cx, cy, r int32, col color) {
	if c.gfx == 0 || r <= 0 {
		return
	}
	br := c.brush(col)
	if br != 0 {
		gpCall("GdipFillEllipseI", c.gfx, br, uintptr(c.S(cx-r)), uintptr(c.S(cy-r)), uintptr(c.S(2*r)), uintptr(c.S(2*r)))
		gpCall("GdipDeleteBrush", br)
	}
}

func (c *canvas) font(name string, px int32, bold bool) uintptr {
	key := fontKey{name, px, bold}
	if f, ok := c.fonts[key]; ok {
		return f
	}
	lf := gpLogFont{Height: -c.S(px), CharSet: 1, Quality: 5} // DEFAULT_CHARSET, CLEARTYPE_QUALITY
	if bold {
		lf.Weight = 700
	} else {
		lf.Weight = 400
	}
	u := syscall.StringToUTF16(name)
	copy(lf.FaceName[:], u)
	var f uintptr
	gpCall("GdipCreateFontFromLogfontW", uintptr(c.hdc), uintptr(unsafe.Pointer(&lf)), uintptr(unsafe.Pointer(&f)))
	c.fonts[key] = f
	return f
}

func (c *canvas) format(flags, align, lineAlign, trim int) uintptr {
	var fp uintptr
	if gpCall("GdipCreateStringFormat", 0, 0, uintptr(unsafe.Pointer(&fp))) != 0 {
		return 0
	}
	gpCall("GdipSetStringFormatFlags", fp, uintptr(flags))
	gpCall("GdipSetStringFormatAlign", fp, uintptr(align))
	gpCall("GdipSetStringFormatLineAlign", fp, uintptr(lineAlign))
	gpCall("GdipSetStringFormatTrimming", fp, uintptr(trim))
	gpCall("GdipSetStringFormatHotkeyPrefix", fp, 0)
	return fp
}

// text 单行文本: align 0=左 1=中 2=右; 垂直居中; 超长省略号
func (c *canvas) text(s string, x, y, w, h int32, name string, px int32, bold bool, col color, align int) {
	if c.gfx == 0 || s == "" {
		return
	}
	f := c.font(name, px, bold)
	if f == 0 {
		return
	}
	u, _ := syscall.UTF16FromString(s)
	fp := c.format(0x1000, align, 1, 3) // NoWrap, LineAlign Center, EllipsisCharacter
	if fp == 0 {
		return
	}
	br := c.brush(col)
	if br != 0 {
		rc := gpRectF{float32(c.S(x)), float32(c.S(y)), float32(c.S(w)), float32(c.S(h))}
		gpCall("GdipDrawString", c.gfx, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), f, uintptr(unsafe.Pointer(&rc)), fp, br)
		gpCall("GdipDeleteBrush", br)
	}
	gpCall("GdipDeleteStringFormat", fp)
}

// textWrap 多行段落 (自动换行, 左上对齐)
func (c *canvas) textWrap(s string, x, y, w, h int32, name string, px int32, bold bool, col color, lineSpacing int32) {
	if c.gfx == 0 || s == "" {
		return
	}
	f := c.font(name, px, bold)
	if f == 0 {
		return
	}
	u, _ := syscall.UTF16FromString(s)
	fp := c.format(0, 0, 0, 1)
	if fp == 0 {
		return
	}
	if lineSpacing > 0 {
		// 行距 = 字体 px 的倍数, 1.0 = 100% (默认)
		// GdipSetStringFormatLineSpacing 接收 REAL 参数, 跳过 (浮点参数不可用), 用默认行距
	}
	br := c.brush(col)
	if br != 0 {
		rc := gpRectF{float32(c.S(x)), float32(c.S(y)), float32(c.S(w)), float32(c.S(h))}
		gpCall("GdipDrawString", c.gfx, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), f, uintptr(unsafe.Pointer(&rc)), fp, br)
		gpCall("GdipDeleteBrush", br)
	}
	gpCall("GdipDeleteStringFormat", fp)
}

// measure 测量单行文本的逻辑宽度 (px)
func (c *canvas) measure(s string, name string, px int32, bold bool) int32 {
	if c.gfx == 0 || s == "" {
		return 0
	}
	f := c.font(name, px, bold)
	if f == 0 {
		return 0
	}
	u, _ := syscall.UTF16FromString(s)
	fp := c.format(0x1000, 0, 0, 0)
	if fp == 0 {
		return 0
	}
	rc := gpRectF{0, 0, 4000, 200}
	var bound gpRectF
	var fitted, lines int32
	gpCall("GdipMeasureString", c.gfx, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), f, uintptr(unsafe.Pointer(&rc)), fp, uintptr(unsafe.Pointer(&bound)), uintptr(unsafe.Pointer(&fitted)), uintptr(unsafe.Pointer(&lines)))
	gpCall("GdipDeleteStringFormat", fp)
	return int32(math.Ceil(float64(bound.W) / float64(c.scale)))
}

func (c *canvas) clip(x, y, w, h int32) {
	if c.gfx == 0 {
		return
	}
	gpCall("GdipSetClipRectI", c.gfx, uintptr(c.S(x)), uintptr(c.S(y)), uintptr(c.S(w)), uintptr(c.S(h)), 0)
}

func (c *canvas) unclip() {
	if c.gfx == 0 {
		return
	}
	gpCall("GdipResetClip", c.gfx)
}

func (c *canvas) flush() {
	if c.gfx != 0 {
		gpCall("GdipFlush", c.gfx, 1)
	}
}
