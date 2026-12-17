package main

// 加密核心: 与 Python 版 v1.1 格式完全兼容
// 算法: AES-256-GCM (encrypt-then-authenticate)
// 密钥派生: scrypt (内存困难型, 抗 GPU 暴力破解)
// 文件格式: FCP1 | version(1) | salt(16) | base_nonce(12) | total(8BE)
//          然后逐块: 块长(4BE) + (nonce+ciphertext+tag)

import (
	"archive/zip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/scrypt"
)

const (
	MAGIC       = "FCP1"
	VERSION     = 1
	SALT_LEN    = 16
	NONCE_LEN   = 12
	TAG_LEN     = 16
	CHUNK_SIZE  = 1 << 20 // 1 MiB 分块
	SCRYPT_N    = 1 << 15 // 32MB 内存
	SCRYPT_R    = 8
	SCRYPT_P    = 1
	HEADER_SIZE = 4 + 1 + SALT_LEN + NONCE_LEN + 8
)

// AppName 应用显示名称
const AppName = "蓝天文件加密解密"

const VERSION_INFO = AppName + " v2.6 (Go / AES-256-GCM / scrypt)"

// UIVersion 界面展示用版本号
const UIVersion = "v2.6"

// 界面状态类别 (Windows / macOS 共用)
const (
	skIdle = iota
	skRun
	skOK
	skErr
)

// ---------- 密钥与加密原语 ----------

func deriveKey(password string, salt []byte) ([]byte, error) {
	return scrypt.Key([]byte(password), salt, SCRYPT_N, SCRYPT_R, SCRYPT_P, 32)
}

// blockNonce 每块唯一 nonce: 4 字节随机前缀 + 8 字节大端块号
func blockNonce(base []byte, idx uint64) []byte {
	n := make([]byte, NONCE_LEN)
	copy(n, base[:4])
	binary.BigEndian.PutUint64(n[4:], idx)
	return n
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// ---------- 默认输出路径 ----------

func defaultOutpath(src string, isEncrypt bool, outdir string) string {
	var name string
	if isEncrypt {
		name = src + ".fcp"
	} else {
		if strings.HasSuffix(strings.ToLower(src), ".fcp") {
			name = src[:len(src)-4]
		} else {
			name = src + ".out"
		}
	}
	if outdir != "" {
		name = filepath.Join(outdir, filepath.Base(name))
	}
	return name
}

// ---------- 加密 ----------

func encryptFile(src, dst, password string, progress func(done, total int64)) error {
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("无法读取文件: %v", err)
	}
	total := info.Size()

	salt := make([]byte, SALT_LEN)
	baseNonce := make([]byte, NONCE_LEN)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return err
	}
	if _, err := io.ReadFull(rand.Reader, baseNonce); err != nil {
		return err
	}
	key, err := deriveKey(password, salt)
	if err != nil {
		return err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return err
	}

	fin, err := os.Open(src)
	if err != nil {
		return err
	}
	defer fin.Close()

	fout, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer fout.Close()

	header := make([]byte, HEADER_SIZE)
	copy(header[0:4], MAGIC)
	header[4] = VERSION
	copy(header[5:5+SALT_LEN], salt)
	copy(header[5+SALT_LEN:5+SALT_LEN+NONCE_LEN], baseNonce)
	binary.BigEndian.PutUint64(header[5+SALT_LEN+NONCE_LEN:], uint64(total))
	if _, err := fout.Write(header); err != nil {
		return err
	}

	nChunks := uint64(1)
	if total > 0 {
		nChunks = uint64((total + CHUNK_SIZE - 1) / CHUNK_SIZE)
	}

	buf := make([]byte, CHUNK_SIZE)
	var idx uint64
	var done int64
	lenBytes := make([]byte, 4)
	for {
		n, err := fin.Read(buf)
		if n > 0 {
			aad := make([]byte, 16)
			binary.BigEndian.PutUint64(aad[0:8], idx)
			binary.BigEndian.PutUint64(aad[8:16], nChunks)
			ct := gcm.Seal(nil, blockNonce(baseNonce, idx), buf[:n], aad)
			binary.BigEndian.PutUint32(lenBytes, uint32(len(ct)))
			if _, err := fout.Write(lenBytes); err != nil {
				return err
			}
			if _, err := fout.Write(ct); err != nil {
				return err
			}
			idx++
			done += int64(n)
			if progress != nil {
				progress(done, total)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if total == 0 { // 空文件写入一块认证数据
		aad := make([]byte, 16)
		binary.BigEndian.PutUint64(aad[0:8], 0)
		binary.BigEndian.PutUint64(aad[8:16], 1)
		ct := gcm.Seal(nil, blockNonce(baseNonce, 0), nil, aad)
		binary.BigEndian.PutUint32(lenBytes, uint32(len(ct)))
		if _, err := fout.Write(lenBytes); err != nil {
			return err
		}
		if _, err := fout.Write(ct); err != nil {
			return err
		}
	}
	return nil
}

// ---------- 解密 ----------

func decryptFile(src, dst, password string, progress func(done, total int64)) error {
	fin, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("无法打开文件: %v", err)
	}
	defer fin.Close()

	head := make([]byte, HEADER_SIZE)
	if _, err := io.ReadFull(fin, head); err != nil {
		return errors.New("不是有效的 FileCipher 加密文件")
	}
	if string(head[0:4]) != MAGIC {
		return errors.New("不是有效的 FileCipher 加密文件")
	}
	if head[4] != VERSION {
		return fmt.Errorf("不支持的版本: %d", head[4])
	}
	salt := head[5 : 5+SALT_LEN]
	baseNonce := head[5+SALT_LEN : 5+SALT_LEN+NONCE_LEN]
	total := int64(binary.BigEndian.Uint64(head[5+SALT_LEN+NONCE_LEN:]))

	key, err := deriveKey(password, salt)
	if err != nil {
		return err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return err
	}

	nChunks := uint64(1)
	if total > 0 {
		nChunks = uint64((total + CHUNK_SIZE - 1) / CHUNK_SIZE)
	}

	fout, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer fout.Close()

	var idx uint64
	var done int64
	sizeBuf := make([]byte, 4)
	for {
		if done >= total {
			// 全部明文已解出: 正常结束。容忍文件尾部被追加的多余字节
			// (否则多余字节会被误读成"块长字段", 报"文件已损坏"误伤)
			break
		}
		if _, err := io.ReadFull(fin, sizeBuf); err != nil {
			break // 数据不足: 交由下方 done!=total 统一判断
		}
		size := binary.BigEndian.Uint32(sizeBuf)
		ct := make([]byte, size)
		if _, err := io.ReadFull(fin, ct); err != nil {
			return cleanupErr(fout, dst, errors.New("文件已损坏(数据不完整)"))
		}
		aad := make([]byte, 16)
		binary.BigEndian.PutUint64(aad[0:8], idx)
		binary.BigEndian.PutUint64(aad[8:16], nChunks)
		plain, err := gcm.Open(nil, blockNonce(baseNonce, idx), ct, aad)
		if err != nil {
			return cleanupErr(fout, dst, errors.New("密码错误或文件已损坏, 无法解密"))
		}
		if _, err := fout.Write(plain); err != nil {
			return err
		}
		idx++
		done += int64(len(plain))
		if progress != nil {
			progress(done, total)
		}
	}
	if done != total {
		return cleanupErr(fout, dst, errors.New("解密数据不完整: 头部记录 "+fmt.Sprint(total)+" 字节, 实际解出 "+fmt.Sprint(done)+" 字节, 文件可能被截断"))
	}
	return nil
}

func cleanupErr(f *os.File, dst string, err error) error {
	f.Close()
	os.Remove(dst)
	return err
}

// ---------- 文件夹支持 ----------
//
// 方案: 文件夹先用 zip 打包(带专用注释标记), 再走与普通文件完全相同的
// FCP1 (AES-256-GCM) 加密流程, 输出「文件夹名.fcp」。
// 解密时先解出临时文件, 若检测到文件夹标记则自动解压还原出同名文件夹。
// 文件本身仍是标准 .fcp 格式, 与普通文件加密结果无法从外观区分, 也兼容旧版解密。

// FolderZipComment 文件夹归档 zip 的注释标记, 解密时据此识别
const FolderZipComment = "FILECIPHER-FOLDER-v1"

// pathSize 返回路径的字节大小: 文件取文件大小, 文件夹递归累加其中普通文件大小
func pathSize(p string) int64 {
	st, err := os.Stat(p)
	if err != nil {
		return 0
	}
	if !st.IsDir() {
		return st.Size()
	}
	var total int64
	_ = filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, e := d.Info(); e == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total
}

// isFolderArchive 判断一个 zip 文件是否由本程序打包的文件夹归档
func isFolderArchive(zipPath string) bool {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return false
	}
	defer zr.Close()
	return zr.Comment == FolderZipComment
}

// zipFolder 把 srcDir 里的内容(不含顶层目录本身)打包为 zipPath, 并写入注释标记
func zipFolder(srcDir, zipPath string, progress func(done, total int64)) error {
	total := pathSize(srcDir)
	if total < 1 {
		total = 1
	}
	out, err := os.Create(zipPath)
	if err != nil {
		return fmt.Errorf("无法创建临时压缩包: %v", err)
	}
	zw := zip.NewWriter(out)
	_ = zw.SetComment(FolderZipComment)
	var done int64
	walkErr := filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == srcDir {
			return nil
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 {
			return nil // 跳过符号链接, 避免循环
		}
		fh, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		fh.Name = name
		if mode.IsDir() {
			fh.Name = name + "/"
			fh.Method = zip.Store
			_, err = zw.CreateHeader(fh)
			return err
		}
		if !mode.IsRegular() {
			return nil // 跳过设备/管道等特殊文件
		}
		fin, err := os.Open(p)
		if err != nil {
			return err
		}
		fh.Method = zip.Deflate
		w, err := zw.CreateHeader(fh)
		if err != nil {
			fin.Close()
			return err
		}
		n, copyErr := io.Copy(w, fin)
		fin.Close()
		if copyErr != nil {
			return copyErr
		}
		done += n
		if progress != nil {
			progress(done, total)
		}
		return nil
	})
	closeErr := zw.Close()
	fileErr := out.Close()
	if walkErr != nil {
		return fmt.Errorf("打包文件夹失败: %v", walkErr)
	}
	if closeErr != nil {
		return closeErr
	}
	return fileErr
}

// forceRemoveAll 删除文件或整个文件夹(先去掉只读属性, 否则 Windows 下可能删不掉); 不存在时返回 nil
func forceRemoveAll(p string) error {
	if _, err := os.Lstat(p); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	_ = filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			_ = os.Chmod(q, 0o600)
		}
		return nil
	})
	return os.RemoveAll(p)
}

// replacePath 把临时文件移动到最终位置; 目标已存在则覆盖(文件直接替换, 目录先移除)
func replacePath(tmp, dst string) error {
	if st, err := os.Lstat(dst); err == nil {
		if st.IsDir() {
			if err := forceRemoveAll(dst); err != nil {
				return err
			}
		} else {
			_ = os.Remove(dst)
		}
	}
	return os.Rename(tmp, dst)
}

// unzipToDir 把 zipPath 解压还原为 dstDir 文件夹(dstDir 已存在则整体覆盖)
func unzipToDir(zipPath, dstDir string, progress func(done, total int64)) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("压缩包损坏: %v", err)
	}
	defer zr.Close()
	if abs, e := filepath.Abs(dstDir); e == nil {
		dstDir = abs
	}

	parent := filepath.Dir(dstDir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp(parent, ".fcp_unzip_")
	if err != nil {
		return fmt.Errorf("无法创建临时目录: %v", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	var total int64
	for _, f := range zr.File {
		total += int64(f.UncompressedSize64)
	}
	if total < 1 {
		total = 1
	}
	var done int64
	for _, f := range zr.File {
		rel := path.Clean(strings.ReplaceAll(f.Name, "\\", "/"))
		if rel == "." || rel == "" {
			continue
		}
		// 防路径穿越: 拒绝绝对路径、.. 与盘符
		if strings.HasPrefix(rel, "/") || rel == ".." || strings.HasPrefix(rel, "../") || strings.Contains(rel, ":") {
			return errors.New("压缩包内含有非法路径, 已中止")
		}
		target := filepath.Join(tmpDir, filepath.FromSlash(rel))
		if !strings.HasPrefix(target, tmpDir+string(os.PathSeparator)) {
			return errors.New("压缩包内含有非法路径, 已中止")
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("解压失败: %v", err)
		}
		w, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			rc.Close()
			return err
		}
		n, copyErr := io.Copy(w, rc)
		rc.Close()
		closeErr := w.Close()
		if copyErr != nil {
			return fmt.Errorf("解压失败: %v", copyErr)
		}
		if closeErr != nil {
			return closeErr
		}
		if !f.Modified.IsZero() {
			_ = os.Chtimes(target, f.Modified, f.Modified)
		}
		done += n
		if progress != nil {
			progress(done, total)
		}
	}
	if err := forceRemoveAll(dstDir); err != nil {
		return fmt.Errorf("无法覆盖已有文件或文件夹: %v", err)
	}
	if err := os.Rename(tmpDir, dstDir); err != nil {
		return fmt.Errorf("还原文件夹失败: %v", err)
	}
	cleanup = false
	return nil
}

// encryptPath 加密路径: 普通文件直接加密; 文件夹先打 zip 再按 .fcp 加密
func encryptPath(src, dst, password string, progress func(done, total int64)) error {
	st, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("无法读取文件: %v", err)
	}
	if !st.IsDir() {
		return encryptFile(src, dst, password, progress)
	}
	if abs, e := filepath.Abs(dst); e == nil {
		dst = abs
	}
	est := pathSize(src)
	if est < 1 {
		est = 1
	}
	// 临时 zip 与目标 .fcp 放同一目录, 保证同盘且空间充足
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".fcp_zip_*")
	if err != nil {
		return fmt.Errorf("无法在输出目录创建临时文件: %v", err)
	}
	tmpZip := tmp.Name()
	tmp.Close()
	_ = os.Remove(tmpZip)
	defer os.Remove(tmpZip)

	// 打包占 25% 进度, 加密占 75%
	zipProg := func(d, t int64) {
		if progress == nil {
			return
		}
		if t <= 0 {
			t = 1
		}
		progress(int64(float64(d)/float64(t)*0.25*float64(est)), est)
	}
	if err := zipFolder(src, tmpZip, zipProg); err != nil {
		return err
	}
	encProg := func(d, t int64) {
		if progress == nil {
			return
		}
		if t <= 0 {
			t = 1
		}
		v := int64(0.25*float64(est)) + int64(float64(d)/float64(t)*0.75*float64(est))
		if v > est {
			v = est
		}
		progress(v, est)
	}
	return encryptFile(tmpZip, dst, password, encProg)
}

// decryptPath 解密路径: 普通 .fcp 还原为文件; 文件夹归档 .fcp 自动解压还原为文件夹
func decryptPath(src, dst, password string, progress func(done, total int64)) error {
	st, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("无法打开文件: %v", err)
	}
	if st.IsDir() {
		return errors.New("这是文件夹，不能解密，请选择 .fcp 文件")
	}
	if abs, e := filepath.Abs(dst); e == nil {
		dst = abs
	}
	// 先解到目标同目录的临时文件, 全部成功后再落到最终位置(失败不破坏已有输出)
	tmpFile, err := os.CreateTemp(filepath.Dir(dst), ".fcp_dec_*")
	if err != nil {
		return fmt.Errorf("无法在输出目录创建临时文件: %v", err)
	}
	tmp := tmpFile.Name()
	tmpFile.Close()
	defer os.Remove(tmp)

	var decTotal int64
	decProg := func(d, t int64) {
		decTotal = t
		if progress != nil {
			progress(d*85/100, t)
		}
	}
	if err := decryptFile(src, tmp, password, decProg); err != nil {
		return err
	}
	if !isFolderArchive(tmp) {
		if err := replacePath(tmp, dst); err != nil {
			return fmt.Errorf("写入输出文件失败: %v", err)
		}
		if progress != nil {
			progress(decTotal, decTotal)
		}
		return nil
	}
	if decTotal < 1 {
		decTotal = 1
	}
	zipProg := func(d, t int64) {
		if progress == nil {
			return
		}
		if t <= 0 {
			t = 1
		}
		v := decTotal*85/100 + d*(decTotal*15/100)/t
		if v > decTotal {
			v = decTotal
		}
		progress(v, decTotal)
	}
	if err := unzipToDir(tmp, dst, zipProg); err != nil {
		return err
	}
	if progress != nil {
		progress(decTotal, decTotal)
	}
	return nil
}

// 运行模式 (跨平台共享, GUI 与 CLI 均使用)
const (
	modeAuto = 0 // 智能处理: 按扩展名自动识别 (.fcp -> 解密, 其余 -> 加密)
	modeEnc  = 1 // 强制加密
	modeDec  = 2 // 强制解密
)

// buildOps 依据模式为每个文件生成操作表: true=加密 false=解密
func buildOps(files []string, mode int) []bool {
	ops := make([]bool, len(files))
	for i, f := range files {
		switch mode {
		case modeEnc:
			ops[i] = true
		case modeDec:
			ops[i] = false
		default: // modeAuto: 自动识别, .fcp 一律解密
			ops[i] = !isFCP(f)
		}
	}
	return ops
}

// isFCP 判断文件是否为 FileCipher 加密格式 (.fcp 后缀)
func isFCP(p string) bool {
	return strings.HasSuffix(strings.ToLower(p), ".fcp")
}

// ---------- 跨平台共享: 文件类型徽章 / 大小格式化 / 使用教程 ----------

// fileBadgeInfo 文件类型徽章的语义信息 (各平台自行映射颜色与图标)
type fileBadgeInfo struct {
	Label string // 非空: 图标块内显示扩展名文字 (如 PDF)
	Kind  string // 语义类型: lock/pdf/doc/xls/ppt/zip/img/txt/vid/aud/exe/file
}

func badgeFor(name string) fileBadgeInfo {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".fcp":
		return fileBadgeInfo{Kind: "lock"}
	case ".pdf":
		return fileBadgeInfo{Label: "PDF", Kind: "pdf"}
	case ".doc", ".docx", ".wps", ".rtf":
		return fileBadgeInfo{Label: "DOC", Kind: "doc"}
	case ".xls", ".xlsx", ".csv", ".et":
		return fileBadgeInfo{Label: "XLS", Kind: "xls"}
	case ".ppt", ".pptx", ".dps":
		return fileBadgeInfo{Label: "PPT", Kind: "ppt"}
	case ".zip", ".rar", ".7z", ".tar", ".gz", ".bz2":
		return fileBadgeInfo{Label: "ZIP", Kind: "zip"}
	case ".png", ".jpg", ".jpeg", ".gif", ".bmp", ".webp", ".svg", ".heic", ".tif", ".tiff":
		return fileBadgeInfo{Label: "IMG", Kind: "img"}
	case ".txt", ".md", ".log", ".ini", ".json", ".xml":
		return fileBadgeInfo{Label: "TXT", Kind: "txt"}
	case ".mp4", ".mov", ".avi", ".mkv", ".wmv":
		return fileBadgeInfo{Label: "VID", Kind: "vid"}
	case ".mp3", ".wav", ".flac", ".aac", ".m4a":
		return fileBadgeInfo{Label: "AUD", Kind: "aud"}
	case ".exe", ".msi", ".dll", ".bat", ".cmd":
		return fileBadgeInfo{Label: "EXE", Kind: "exe"}
	default:
		return fileBadgeInfo{Kind: "file"}
	}
}

// fileBadge 返回文件或文件夹的类型徽章信息
func fileBadge(name string, isDir bool) fileBadgeInfo {
	if isDir {
		return fileBadgeInfo{Kind: "dir"}
	}
	return badgeFor(name)
}

// parsePathText 解析剪贴板里的路径文本 (复制文件夹地址 / 地址栏 / 属性里复制的路径),
// 按行拆分, 去掉首尾空白与引号, 兼容 file:// URL, 只返回磁盘上真实存在的路径。
func parsePathText(text string) []string {
	var out []string
	lines := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' })
	for _, line := range lines {
		s := strings.TrimSpace(line)
		s = strings.Trim(s, "\"'")
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		low := strings.ToLower(s)
		if strings.HasPrefix(low, "file:") {
			rest := s[len("file:"):]
			rest = strings.TrimPrefix(rest, "//")
			if strings.HasPrefix(strings.ToLower(rest), "localhost/") {
				rest = rest[len("localhost"):]
			}
			if u, err := url.PathUnescape(rest); err == nil {
				rest = u
			}
			if len(rest) >= 3 && rest[0] == '/' && rest[2] == ':' {
				rest = rest[1:] // /C:/xxx -> C:/xxx
			}
			if os.PathSeparator == '\\' {
				rest = strings.ReplaceAll(rest, "/", "\\")
			}
			s = rest
		}
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, err := os.Stat(s); err != nil {
			continue
		}
		dup := false
		for _, e := range out {
			if e == s {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, s)
		}
	}
	return out
}

// humanSize 把字节数格式化为易读大小
func humanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	v := float64(n)
	for _, u := range units {
		v /= 1024
		if v < 1024 || u == "TB" {
			if v < 10 {
				return fmt.Sprintf("%.1f %s", v, u)
			}
			return fmt.Sprintf("%.0f %s", v, u)
		}
	}
	return fmt.Sprintf("%d B", n)
}

// helpStep 使用教程中的一个步骤 (Windows / macOS 界面共用同一份文案)
type helpStep struct {
	Title string
	Desc  string
}

var HelpSteps = []helpStep{
	{"添加文件 / 文件夹", "把文件或文件夹拖进窗口，或点「选择文件」「选择文件夹」；也可以复制文件 / 文件夹地址后在窗口里粘贴（Windows 按 Ctrl+V，Mac 点「粘贴地址」）。"},
	{"输入密码", "默认 123，建议改成自己的密码。加密需要两次输入一致；点密码框右侧的眼睛图标可查看密码。"},
	{"选择输出位置", "默认保存在源文件旁边：加密生成「原名.fcp」，解密还原原文件或文件夹；也可以指定其他目录。"},
	{"点击按钮", "「智能处理」自动识别：.fcp 文件解密，其他文件和文件夹加密；也可用「仅加密」「仅解密」。"},
	{"右键菜单（Windows）", "双击程序目录里的「安装右键菜单.bat」，之后右键文件或文件夹就可以选「加密 / 解密」。"},
	{"解密收到的文件", "把 .fcp 文件拖进来，输入对方告知的密码，点「智能处理」即可还原出原文件或文件夹。"},
}
