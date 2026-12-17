# 蓝天快速加密解密 (FileCipher) v2.4

轻量、离线、跨平台的文件加密 / 解密工具：**AES-256-GCM 认证加密 + scrypt 密钥派生**，加密结果 `.fcp` 在 **Windows 与 macOS 之间完全互通**。

- **新版界面（v2.4）**：告别传统控件，改为现代浅色卡片式设计——白色圆角卡片、蓝色主操作按钮、文件类型图标、胶囊状态徽章（将加密 / 已加密 / 失败）、顶部轻提示、应用图标。
  - Windows：windigo 主窗口 + GDI+ 自绘（双缓冲、高 DPI 适配、Win11 原生圆角），输入框保留原生 EDIT（输入法 / 密码圆点 / 选中复制都正常）。
  - macOS：Fyne v2 自定义主题，与 Windows 版同一套配色、圆角与布局语言。
- **三步上手**：拖入文件 → 输入密码 → 点「智能处理」。完整图文说明见 **[使用教程.md](使用教程.md)**，应用内右上角「使用说明」也能随时查看。
- **`.fcp` 格式 v1 兼容**：与 Python v1.1 / Go v2.0–v2.3 加密的文件完全互通。

## 使用教程（简版）

1. **添加文件**：把文件拖进窗口，或点「选择文件」；支持一次多个文件。Windows 还支持 `Ctrl+C` 复制文件后 `Ctrl+V` 粘贴进窗口。
2. **输入密码**：默认 `123`，建议修改；加密需两次一致，点眼睛图标可查看密码。
3. **点「智能处理」**：`.fcp` 自动解密，其他文件自动加密；也可用「仅加密」「仅解密」强制指定。完成后每行右侧显示「已加密 / 已解密」徽章。

输出默认保存在源文件旁：加密生成 `原文件名.fcp`，解密还原为原文件名；可在「输出位置」切到「指定目录」另存。

详细步骤、常见场景、CLI 速查与 FAQ 见 **[使用教程.md](使用教程.md)**。

## 界面一览（v2.4）

| 区域 | 说明 |
| --- | --- |
| 顶部 | 品牌图标 + 标题 + 版本号 + 「使用说明」入口 |
| 文件卡片 | 空状态为拖放引导 + 「选择文件」「粘贴剪贴板」；有文件后显示列表：类型图标、文件名 / 路径、大小、「将加密 / 将解密 / 处理中 / 已加密 / 已解密 / 失败」徽章、逐行移除 |
| 设置卡片 | 密码（带显示切换）、确认密码；输出位置分段选择（与源文件同目录 / 指定目录 + 浏览）；安全提示 |
| 底部 | 状态行 + 进度条（运行 / 完成时显示）；「仅加密」「仅解密」「智能处理」按钮 |
| 浮层 | 顶部轻提示（成功 / 警告 / 错误）、覆盖确认弹层、「使用教程」弹层 |

## 功能清单

- 智能处理（按扩展名自动识别加密 / 解密）、仅加密、仅解密
- 拖入多文件、多选文件对话框、剪贴板粘贴（Windows）、逐行移除、清空
- 默认密码 `123`；纯解密任务跳过确认密码
- 输出目录默认与源文件同目录，可指定其他目录
- 覆盖前确认；错误密码 / 损坏文件不残留半成品输出
- 后台线程处理 + 进度条，UI 不卡顿；任意大小文件（1 MiB 分块流式）
- 尾部多余字节容忍（v2.2 起）：`.fcp` 经聊天工具转发后末尾被追加少量字节仍可正常解密；截断或中间篡改会明确报错
- 命令行模式（CLI）与交互模式（`-i`）保留

## 下载与运行

### Windows

- `dist/蓝天快速加密解密.exe`（与 `dist/FileCipher.exe` 相同，单文件免安装，双击即用）
- `FileCipher-cli.exe` / `dist/FileCipher-cli.exe`：命令行版（无参数双击同样进入 GUI，无黑框）
- 已嵌入应用图标（exe 图标 + 标题栏 + 任务栏）

### macOS（通用二进制：Apple Silicon + Intel）

源码托管：`https://github.com/kaixin88/filecipher`（公开）

1. 打开仓库 → **Actions** → 最新一次成功的 **Build macOS** → 底部 **Artifacts** → 下载 `FileCipher-mac.zip`
2. 解压得到 **蓝天快速加密解密.app**，拖入「应用程序」即可
3. 未做 Apple 开发者签名，首次打开若被 Gatekeeper 拦截：在访达中 **右键 App → 打开**，或终端执行：
   `xattr -dr com.apple.quarantine /Applications/蓝天快速加密解密.app`

macOS 命令行版可在任意平台交叉编译（无需 Fyne / CGO）：

```bash
GOOS=darwin GOARCH=arm64 go build -ldflags "-s -w" -o FileCipher-mac .
```

## 命令行用法

```
FileCipher.exe encrypt <文件> [-o 输出] [-p 密码] [-f]   # 加密
FileCipher.exe decrypt <文件> [-o 输出] [-p 密码] [-f]   # 解密
FileCipher.exe -i              # 命令行交互模式
FileCipher.exe -g              # 强制图形界面
FileCipher.exe --help          # 帮助
```

`[-f]` 表示强制覆盖已存在的输出文件；不带 `-p` 时交互输入密码。

## 文件格式

`.fcp` = `FCP1` 魔数 + 版本字节 + 16B 盐 + 12B base nonce + 8B 原始大小 + 分块密文（1 MiB/块，每块 AES-256-GCM 认证，AAD 含块序号与总块数）。scrypt(N=2^15, r=8, p=1) 派生 256 位密钥。

与 Python v1.1 / Go v2.0–v2.3 完全二进制兼容。

## 源码结构

```
FileCipherGo/
├── core.go                  # 加密核心 (AES-256-GCM + scrypt) + 跨平台共享工具/文案
├── gdiplus.go               # (Windows) GDI+ 平面 API 纯 Go 封装 (圆角/文字/图标)
├── gui.go                   # (Windows) windigo 主窗口 + GDI+ 自绘现代界面
├── gui_mac.go               # (macOS)  Fyne v2 自定义主题现代界面
├── main.go                  # 入口 (无参 → GUI; encrypt/decrypt → CLI; -i 交互)
├── icon.ico / rsrc_windows_amd64.syso  # Windows 应用图标资源 (仅 Windows 链接, macOS 自动忽略)
├── icon.png                 # 应用图标 (macOS 嵌入 + CI 生成 .icns)
├── 使用教程.md              # 简明使用教程
├── .github/workflows/build-mac.yml  # macOS 云端构建 (universal + icns + .app)
├── dist/                    # 构建产物 (gitignore)
└── test/                    # 本地回归/UI 自动化脚本与截图 (gitignore)
```

## 编译（开发者）

```bash
export PATH="/c/Users/zlwdr/.workbuddy/binaries/go/go/bin:$PATH"
export GOPATH="C:/Users/zlwdr/.workbuddy/binaries/go/gopath"
export GOCACHE="C:/Users/zlwdr/.workbuddy/binaries/go/gocache"
export GOPROXY="https://goproxy.cn,direct"
export GOTOOLCHAIN=local

# Windows GUI (windowsgui 子系统, 双击无黑框; 自动链接 rsrc.syso 图标资源)
go build -ldflags "-s -w -H windowsgui" -o dist/FileCipher.exe .

# Windows CLI (console 子系统; runGUI 内 FreeConsole 双击时自动消黑框)
go build -ldflags "-s -w" -o FileCipher-cli.exe .

# 重新生成图标资源 (可选)
go run github.com/akavel/rsrc@v0.10.2 -ico icon.ico -o rsrc_windows_amd64.syso
```

> 调试高 DPI：设置环境变量 `FILECIPHER_UI_SCALE=1.25` 可按 125% 缩放启动界面。

## 回归测试

```bash
cd FileCipherGo/test
python regression.py        # 12 项加解密 CLI 回归 (小/大/空/错误密码)
python ui_v24_test.py       # v2.4 界面自动化: 拖入/智能处理/覆盖确认/使用教程/指定目录/错误密码
python console_check.py     # 双击无黑框检测
```

## 安全与注意事项

- **密码务必牢记**：没有找回机制，密码丢失 = 文件永久无法解密
- 密码错误 / 文件被篡改 / 文件被截断 → 明确报错，且不会残留半成品输出文件
- 加密不等于防窥探：请使用足够强的密码（建议 ≥12 位混合），并通过不同渠道告知对方
