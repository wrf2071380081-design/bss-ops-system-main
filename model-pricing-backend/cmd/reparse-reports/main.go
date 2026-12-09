// Command reparse-reports 把历史压测报告里的「有效成功率」回填到 test_report。
//
// 背景（2026-12-09）：解析器一开始只取 RPS/TPS，没读平台报告里的
// ok / errors / requests 三列，于是老数据的 availability / sample_count 是 NULL，
// 界面只能显示「—」。新解析逻辑上线后，新跑的任务会自动带上；**历史行不会自动更新**，
// 这个工具就是为此存在的。
//
// 它做的事（幂等）：
//
//	SELECT test_report 里 availability IS NULL 且 report_file 非空的压测报告
//	  → 读报告文件（本地目录或 COS）
//	  → 用与线上完全相同的解析器（testplatform.Interpret）重算
//	  → 只在算出了成功率时 UPDATE availability / sample_count / error_rate
//
// 用法：
//
//	go run ./cmd/reparse-reports            # 真写库
//	go run ./cmd/reparse-reports -dry-run   # 只打印将要写什么
//
// 报告文件位置默认取配置里的 test_platform.report_dir（bin/test-reports）；
// 配了 COS 环境变量且 report_file 是带 "/" 的 key 时从 COS 读。
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"model_bss/internal/domain/supply"
	"model_bss/internal/domain/testplatform"
	"model_bss/internal/infra/config"
	"model_bss/internal/infra/supplyfiles"
	"model_bss/internal/infra/supplypg"
)

func main() {
	dryRun := flag.Bool("dry-run", false, "只打印，不写库")
	advanceState := flag.Bool("advance-state", false, "回填后按新口径（有效成功率）重新评估资源状态")
	configPath := flag.String("config", "", "配置文件路径（默认取 MODEL_BSS_CONFIG，再退到 configs/config.yaml）")
	limit := flag.Int("limit", 200, "最多处理多少行")
	flag.Parse()

	// -config 只是把 MODEL_BSS_CONFIG 提前设好：config.Load() 读的就是它。
	// 服务器上源码包没有 configs/config.yaml（被 gitignore），所以要显式指向
	// 部署目录里的那份，例如：
	//   go run ./cmd/reparse-reports -config /app/model_bss/configs/config.yaml -advance-state
	if path := strings.TrimSpace(*configPath); path != "" {
		if _, err := os.Stat(path); err != nil {
			log.Fatalf("配置文件不可读：%s（%v）", path, err)
		}
		if err := os.Setenv("MODEL_BSS_CONFIG", path); err != nil {
			log.Fatalf("设置 MODEL_BSS_CONFIG 失败：%v", err)
		}
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	dsn := fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=%s",
		cfg.Database.User, cfg.Database.Password, cfg.Database.Host, cfg.Database.Port, cfg.Database.DBName, cfg.Database.SSLMode)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()

	reportDir := strings.TrimSpace(cfg.TestPlatform.ReportDir)
	if reportDir == "" {
		reportDir = filepath.Join("bin", "test-reports")
	}
	var objects *supplyfiles.COSObjectStore
	if store, objErr := supplyfiles.NewCOSObjectStoreFromEnv(); objErr == nil {
		objects = store
		log.Printf("COS 已配置：带 / 的 report_file 从桶里读")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	rows, err := db.QueryContext(ctx, `
SELECT r.id, r.test_job_id, r.resource_id, coalesce(r.report_file,''), coalesce(j.status,''), coalesce(j.verdict,''), coalesce(j.response_summary::text,'')
  FROM public.test_report r
  JOIN public.test_job j ON j.id = r.test_job_id
 WHERE j.category = 'stress'
   AND r.availability IS NULL
   AND coalesce(r.report_file,'') <> ''
 ORDER BY r.id DESC
 LIMIT $1`, *limit)
	if err != nil {
		log.Fatalf("query reports: %v", err)
	}
	defer rows.Close()

	type candidate struct {
		id, jobID, resourceID int64
		reportFile            string
		status, verdict       string
		summary               string
	}
	var list []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.jobID, &c.resourceID, &c.reportFile, &c.status, &c.verdict, &c.summary); err != nil {
			log.Fatalf("scan: %v", err)
		}
		list = append(list, c)
	}
	if err := rows.Err(); err != nil {
		log.Fatalf("rows: %v", err)
	}
	// 状态重算要用线上同一个 store（含阈值与控制快照写入）。
	var stateStore *supplypg.TestPlatformStore
	if *advanceState && !*dryRun {
		store, storeErr := supplypg.NewTestPlatformStore(db, "public", reportDir)
		if storeErr != nil {
			log.Fatalf("init state store: %v", storeErr)
		}
		state, stateErr := supplypg.NewResourceStateStore("public", appendResourceStateLog)
		if stateErr != nil {
			log.Fatalf("init resource state store: %v", stateErr)
		}
		stateStore = store.WithResourceState(state).WithStressMinSuccessRate(cfg.TestPlatform.StressMinSuccessRate)
	}

	// 没有待回填的行时不要直接退出：-advance-state 还要对"已回填但状态没推进"的任务重算。
	if len(list) == 0 && stateStore == nil {
		fmt.Println("没有需要回填的报告（availability 都已就绪）。")
		return
	}
	if len(list) == 0 {
		fmt.Println("没有需要回填的报告（availability 都已就绪），继续按新口径重算状态。")
	}

	var updated, skipped, advanced int
	for _, c := range list {
		document, err := loadReport(ctx, reportDir, objects, c.reportFile)
		if err != nil {
			log.Printf("跳过 report=%d（%s）：读取报告失败：%v", c.id, c.reportFile, err)
			skipped++
			continue
		}
		outcome := testplatform.Interpret(testplatform.CategoryStress, testplatform.JobState{
			Status: c.status, Verdict: c.verdict, Summary: []byte(c.summary),
		}, document)
		if outcome.Availability == nil {
			fmt.Printf("跳过 report=%d：报告里没有成功率列（老格式）\n", c.id)
			skipped++
			continue
		}
		fmt.Printf("report=%d job=%d availability=%s sample=%v fail=%v\n",
			c.id, c.jobID, *outcome.Availability, ptrOf(outcome.SampleCount), ptrOf(outcome.FailureCount))
		if *dryRun {
			continue
		}
		if _, err := db.ExecContext(ctx, `
UPDATE public.test_report
   SET availability = $2::numeric, sample_count = $3::integer, error_rate = $4::numeric
 WHERE id = $1 AND availability IS NULL`,
			c.id, *outcome.Availability, nullableInt(outcome.SampleCount), errorRateValue(outcome)); err != nil {
			log.Printf("更新 report=%d 失败：%v", c.id, err)
			skipped++
			continue
		}
		updated++
	}

	// -advance-state 的第二步：已经回填过（availability 已有值）、但资源还停在待测试
	// 的压测任务也要按新口径重算一遍——否则本次改动之前跑过的数据永远不会推进。
	// ReevaluateStressState 是幂等的（资源不是 PENDING_TEST 就直接返回）。
	if stateStore != nil {
		jobs, jobErr := stateStore.PendingStressJobs(ctx, *limit)
		if jobErr != nil {
			log.Printf("查询待重算任务失败：%v", jobErr)
		}
		for _, jobID := range jobs {
			moved, moveErr := stateStore.ReevaluateStressState(ctx, jobID)
			switch {
			case moveErr != nil:
				log.Printf("job=%d 状态重算失败：%v", jobID, moveErr)
			case moved:
				advanced++
				fmt.Printf("job=%d → 资源状态已推进\n", jobID)
			}
		}
	}
	fmt.Printf("\n完成：更新 %d 条，跳过 %d 条，状态推进 %d 条（dry-run=%v）\n", updated, skipped, advanced, *dryRun)
}

// loadReport 读报告正文：带 "/" 的 key 走 COS，否则当本地文件名。
func loadReport(ctx context.Context, dir string, objects *supplyfiles.COSObjectStore, name string) ([]byte, error) {
	if strings.Contains(name, "/") {
		if objects == nil {
			return nil, fmt.Errorf("COS 未配置，无法读取 key %s", name)
		}
		return objects.Get(ctx, name)
	}
	if filepath.Base(name) != name {
		return nil, fmt.Errorf("非法的报告文件名：%s", name)
	}
	return os.ReadFile(filepath.Join(dir, name))
}

func ptrOf(value *int64) string {
	if value == nil {
		return "—"
	}
	return strconv.FormatInt(*value, 10)
}

func nullableInt(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

// errorRateValue 与写入侧同一口径：失败数 / 总请求数。
func errorRateValue(outcome testplatform.Outcome) any {
	if outcome.SampleCount == nil || outcome.FailureCount == nil || *outcome.SampleCount <= 0 {
		return nil
	}
	return strconv.FormatFloat(float64(*outcome.FailureCount)/float64(*outcome.SampleCount), 'f', 4, 64)
}

// appendResourceStateLog 是 ResourceStateStore 要求的审计写入口。
//
// **必须真写 operation_log**：控制快照就是这个表里的最后一条记录，
// ResourceStateStore 更新完会回读它做一致性校验（appendContext→head）。
// 用一个空实现（noop）会让回读拿到旧快照，整笔判定 ErrReadContract
// —— 2026-12-09 实测：reparse 每单都报 "standard model read adapter returned
// inconsistent data"，其实跟模型无关，是这里没写快照。
//
// 与 cmd/server 的 appendSupplyResourceLog 完全同口径：先校验 JSON，
// 再补 operator_name_snapshot。
func appendResourceStateLog(ctx context.Context, tx *sql.Tx, entry supplypg.ResourceStateLog) error {
	if tx == nil || !json.Valid(entry.After) || (len(entry.Before) > 0 && !json.Valid(entry.Before)) {
		return supply.ErrReadContract
	}
	var before any
	if len(entry.Before) > 0 {
		before = string(entry.Before)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO public.operation_log(entity_type,entity_id,action,operator_id,operator_name_snapshot,"before","after",reason,request_id,created_at)
VALUES($1,$2,$3,$4,(SELECT name FROM public.internal_staff WHERE id=$4),$5::jsonb,$6::jsonb,$7,$8,$9)`,
		entry.EntityType, entry.EntityID, entry.Action, entry.ActorID, before, string(entry.After), entry.Reason, entry.RequestID, entry.OccurredAt.UTC())
	return err
}
