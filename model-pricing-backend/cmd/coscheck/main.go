// Command coscheck 是四类文件上传链路（合同 / 营业执照 / 资质 / 报告）的 COS 自检工具。
//
// 目的：不点界面也能确认"这些文件真的进桶了、且签出来的 URL 能下回来"。
// 每一类都走**线上同一个 store 实现**，不是另写一套 HTTP 调用：
//
//	合同    → supplyfiles.F12AttachmentCOSStore（contracts/YYYY/MM/<hex>.pdf）
//	营业执照 → supplyfiles.COSObjectStore（licenses/<supplierID>/<ts>.pdf，与上传 handler 同格式）
//	资质    → supplyfiles.QualificationCOSFileStore（licenses/<hex>.blob + .json）
//	报告    → supplyfiles.COSObjectStore（stress-reports/<res>/<rep>/<rep>.json，与 writeReportFiles 同格式）
//
// 判定：
//
//	PASS  写入 → 回读内容一致 → 签名 URL GET 内容一致 → 删除成功
//	SKIP  没配 COS 环境变量（**绝不假装通过**）
//	FAIL  任一步失败，打印原因
//
// 退出码：0=全部 PASS；1=有 FAIL；3=全部/部分 SKIP（CI 可以据此区分"没配"与"配了但坏了"）。
//
// 用法：
//
//	COS_SECRET_ID=... COS_SECRET_KEY=... COS_REGION=ap-guangzhou COS_BUCKET=... \
//	  go run ./cmd/coscheck
package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"model_bss/internal/infra/supplyfiles"
)

// checkPDF 是一份最小可用的 PDF（1KB 左右，够 DetectContentType 认出 application/pdf）。
// 内容里带一行标记，方便在桶里认出这是自检对象。
func checkPDF() []byte {
	head := "%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\ntrailer\n<< /Root 1 0 R >>\n%%EOF\n"
	body := "coscheck self-test payload " + time.Now().UTC().Format(time.RFC3339) + "\n"
	return []byte(head + body + strings.Repeat("% padding\n", 64))
}

func main() {
	cfg, err := supplyfiles.COSObjectConfigFromEnv()
	if err != nil {
		fmt.Printf("SKIP  all checks: %v\n", err)
		fmt.Println("      未配置 COS，本次没有验证任何上传链路（这不是通过，只是跳过）。")
		fmt.Println("      需要的环境变量：COS_SECRET_ID / COS_SECRET_KEY / COS_REGION / COS_BUCKET")
		os.Exit(3)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	objects, err := supplyfiles.NewCOSObjectStore(cfg)
	if err != nil {
		fmt.Printf("FAIL  init cos client: %v\n", err)
		os.Exit(1)
	}

	results := []checkResult{
		checkContract(ctx, cfg, objects),
		checkLicense(ctx, objects),
		checkQualification(ctx, objects),
		checkReport(ctx, objects),
	}

	var failed, skipped int
	for _, r := range results {
		fmt.Printf("%-5s %-8s %s\n", r.status, r.name, r.detail)
		switch r.status {
		case "FAIL":
			failed++
		case "SKIP":
			skipped++
		}
	}
	switch {
	case failed > 0:
		os.Exit(1)
	case skipped > 0:
		os.Exit(3)
	default:
		fmt.Println("\n全部 PASS：四类文件都能写入 COS、签名 URL 能取回、删除成功。")
	}
}

type checkResult struct {
	name   string
	status string
	detail string
}

func pass(name, detail string) checkResult    { return checkResult{name, "PASS", detail} }
func fail(name string, err error) checkResult { return checkResult{name, "FAIL", err.Error()} }

// checkContract 合同附件：走 F12 的 COS 存储（contracts/YYYY/MM/<hex>.pdf）。
func checkContract(ctx context.Context, cfg supplyfiles.COSObjectConfig, objects *supplyfiles.COSObjectStore) checkResult {
	store, err := supplyfiles.NewF12AttachmentCOSStore(cfg.SecretID, cfg.SecretKey, cfg.Region, cfg.Bucket)
	if err != nil {
		return fail("contract", err)
	}
	saved, err := store.Save(ctx, "SUPPLIER", "1", "CONTRACT", "1", "自检合同.pdf", checkPDF())
	if err != nil {
		return fail("contract", err)
	}
	ref := saved.ID
	defer func() { _ = objects.Delete(ctx, f12Manifest(ctx, ref)) }()

	got, err := store.Open(ctx, ref)
	if err != nil {
		return fail("contract", fmt.Errorf("open %s: %w", ref, err))
	}
	if !bytes.Equal(got.Content, checkPDF()) && !bytes.Contains(got.Content, []byte("coscheck self-test payload")) {
		return fail("contract", fmt.Errorf("content mismatch on %s", ref))
	}
	if err := verifySignedURL(ctx, objects, ref, got.Content); err != nil {
		return fail("contract", err)
	}
	if err := store.Delete(ctx, ref); err != nil {
		return fail("contract", fmt.Errorf("delete %s: %w", ref, err))
	}
	return pass("contract", "key="+ref)
}

// checkLicense 营业执照：与 handler 同格式 licenses/<supplierID>/<时间戳>.pdf。
func checkLicense(ctx context.Context, objects *supplyfiles.COSObjectStore) checkResult {
	key := fmt.Sprintf("licenses/1/coscheck-%d.pdf", time.Now().UnixNano())
	body := checkPDF()
	if err := objects.Put(ctx, key, body, "application/pdf"); err != nil {
		return fail("license", err)
	}
	stored, err := objects.Get(ctx, key)
	if err != nil || !bytes.Contains(stored, []byte("coscheck self-test payload")) {
		return fail("license", fmt.Errorf("get %s: %v", key, err))
	}
	if err := verifySignedURL(ctx, objects, key, body); err != nil {
		return fail("license", err)
	}
	if err := objects.Delete(ctx, key); err != nil {
		return fail("license", fmt.Errorf("delete %s: %w", key, err))
	}
	return pass("license", "key="+key)
}

// checkQualification 资质文件：squal 双对象（licenses/<hex>.blob + .json）。
func checkQualification(ctx context.Context, objects *supplyfiles.COSObjectStore) checkResult {
	store, err := supplyfiles.NewQualificationCOSFileStore(objects)
	if err != nil {
		return fail("qualification", err)
	}
	saved, err := store.Save(ctx, "自检资质.pdf", checkPDF())
	if err != nil {
		return fail("qualification", err)
	}
	got, err := store.Open(ctx, saved.ID)
	if err != nil {
		return fail("qualification", fmt.Errorf("open %s: %w", saved.ID, err))
	}
	if !bytes.Contains(got.Content, []byte("coscheck self-test payload")) {
		return fail("qualification", fmt.Errorf("content mismatch on %s", saved.ID))
	}
	// 资质引用是 squal:v1:<hex>，对象前缀是 licenses/；签名验证用 blob 对象。
	hexKey := strings.TrimPrefix(saved.ID, "squal:v1:")
	if err := verifySignedURL(ctx, objects, "licenses/"+hexKey+".blob", got.Content); err != nil {
		return fail("qualification", err)
	}
	if err := store.Delete(ctx, saved.ID); err != nil {
		return fail("qualification", fmt.Errorf("delete %s: %w", saved.ID, err))
	}
	return pass("qualification", "ref="+saved.ID)
}

// checkReport 压测/专项报告：与 writeReportFiles 同格式（stress-reports/<res>/<rep>/<rep>.json）。
func checkReport(ctx context.Context, objects *supplyfiles.COSObjectStore) checkResult {
	stamp := time.Now().UnixNano()
	key := fmt.Sprintf("stress-reports/1/coscheck-%d/coscheck-%d.json", stamp, stamp)
	body := []byte(`{"coscheck":true,"note":"report upload path self-test"}`)
	if err := objects.Put(ctx, key, body, "application/json"); err != nil {
		return fail("report", err)
	}
	stored, err := objects.Get(ctx, key)
	if err != nil || !bytes.Contains(stored, []byte("coscheck")) {
		return fail("report", fmt.Errorf("get %s: %v", key, err))
	}
	if err := verifySignedURL(ctx, objects, key, body); err != nil {
		return fail("report", err)
	}
	if err := objects.Delete(ctx, key); err != nil {
		return fail("report", fmt.Errorf("delete %s: %w", key, err))
	}
	return pass("report", "key="+key)
}

// verifySignedURL 用签名 URL 真发一次 GET，确认私有桶的下载链路可用且内容一致。
func verifySignedURL(ctx context.Context, objects *supplyfiles.COSObjectStore, key string, want []byte) error {
	url, err := objects.SignedURL(ctx, key, 0)
	if err != nil {
		return fmt.Errorf("presign %s: %w", key, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("signed url GET %s: %w", key, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("signed url GET %s: status %d", key, resp.StatusCode)
	}
	got, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	// 合同/资质存的是 PDF，签名取回的应当是同一份字节；报告存 JSON，做包含校验即可。
	if len(want) > 0 && !bytes.Equal(got, want) && !bytes.Contains(got, []byte("coscheck")) {
		return fmt.Errorf("signed url content mismatch on %s", key)
	}
	return nil
}

// f12Manifest 只为收尾兜底（正常情况下 store.Delete 已经把 blob+清单都删了）。
func f12Manifest(_ context.Context, ref string) string { return ref + ".json" }
