package supplyfiles

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 合同附件 key 的新形状（2026-12-09）：contracts/YYYY/MM/<32hex><ext>。
func TestNewF12AttachmentRef(t *testing.T) {
	at := time.Date(2026, 12, 9, 10, 30, 0, 0, time.UTC)
	ref, err := newF12AttachmentRef(at, ".pdf")
	if err != nil {
		t.Fatalf("new ref: %v", err)
	}
	if !strings.HasPrefix(ref, "contracts/2026/12/") || !strings.HasSuffix(ref, ".pdf") {
		t.Fatalf("ref 形状不对：%s", ref)
	}
	if !validF12AttachmentRef(ref) {
		t.Fatalf("生成的 ref 应通过校验：%s", ref)
	}
	// 大小写归一 + 去掉不支持的后缀
	ref2, _ := newF12AttachmentRef(at, "PNG")
	if !strings.HasSuffix(ref2, ".png") {
		t.Fatalf("扩展名应小写且带点：%s", ref2)
	}
	ref3, _ := newF12AttachmentRef(at, ".exe")
	if strings.HasSuffix(ref3, ".exe") {
		t.Fatalf("不支持的扩展名不该进 key：%s", ref3)
	}
}

// 新格式之外一律不认（旧的 f12 前缀不再兼容）。
func TestValidF12AttachmentRef(t *testing.T) {
	ok := []string{
		"contracts/2026/12/0123456789abcdef0123456789abcdef.pdf",
		"contracts/2026/12/0123456789abcdef0123456789abcdef",
		"contracts/2026/12/0123456789abcdef0123456789abcdef.docx",
	}
	for _, ref := range ok {
		if !validF12AttachmentRef(ref) {
			t.Fatalf("应通过：%s", ref)
		}
	}
	bad := []string{
		"f12:v1:0123456789abcdef0123456789abcdef",
		"contracts/2026/12/0123456789abcdef0123456789abcdef.EXE",
		"contracts/2026/12/0123456789abcdef0123456789abcdef.toolongext",
		"contracts/2026/12/0123456789abcdef0123456789abcde.pdf", // 31 位
		"contracts/2026/1/0123456789abcdef0123456789abcdef.pdf", // 月份没有补零
		"../../etc/passwd",
		"contracts/2026/12/0123456789abcdef0123456789abcdef.pdf/../x",
	}
	for _, ref := range bad {
		if validF12AttachmentRef(ref) {
			t.Fatalf("不该通过：%s", ref)
		}
	}
}

// 端到端（本地存储）：Save 写的是 contracts/YYYY/MM/<hex>.<ext>，
// 读回内容一致，删除后 blob 与清单都不在了。
func TestF12AttachmentFileStoreUsesPathKey(t *testing.T) {
	root := t.TempDir()
	store, err := NewF12AttachmentFileStore(root)
	if err != nil {
		t.Fatal(err)
	}
	// 一份最小合法 PDF（头部 enough for DetectContentType + 长度 >= 8）
	pdf := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	saved, err := store.Save(context.Background(), "SUPPLIER", "15", "CONTRACT", "49", "合同附件.pdf", pdf)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	ref := saved.ID
	if !validF12AttachmentRef(ref) || !strings.HasSuffix(ref, ".pdf") {
		t.Fatalf("ref 形状不对：%s", ref)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(ref))); err != nil {
		t.Fatalf("blob 应落在 root 下对应路径：%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f12ManifestKey(ref)))); err != nil {
		t.Fatalf("清单应落在 key+'.json'：%v", err)
	}
	got, err := store.Open(context.Background(), ref)
	if err != nil || string(got.Content) != string(pdf) || got.Name != "合同附件.pdf" {
		t.Fatalf("open 读回不一致：%v", err)
	}
	if err := store.Delete(context.Background(), ref); err != nil {
		t.Fatalf("delete: %v", err)
	}
	for _, target := range []string{ref, f12ManifestKey(ref)} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(target))); !os.IsNotExist(err) {
			t.Fatalf("删除后不该还在：%s", target)
		}
	}
}
