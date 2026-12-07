package supplypg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"model_bss/internal/domain/supply"
)

// 「写后读一致」契约测试（2026-12-07 事故后补）。
//
// 为什么必须有：12-04 的 152 行全降级，本质是「写入的快照」与「读取的校验」
// 之间没有回归保护——校验一收紧，没人知道写出去的东西读不回来。
// 这条测试把「Create + AppendVersion → 立刻 GetModel」钉死：读回的 Data 必须与
// 写入的完全一致，时间戳精确到微秒（PostgreSQL timestamptz 的精度）。
//
// 全部在一个事务里做完再回滚：**不会往标准模型库里留任何数据**。
//
//	TEST_DSN="postgres://app:dev_only@127.0.0.1:5433/model_bss?sslmode=disable" \
//	  go test ./internal/infra/supplypg -run TestModelWriteReadRoundTrip -v
func TestModelWriteReadRoundTrip(t *testing.T) {
	db, err := sql.Open("pgx", integrationTestDSN(t, "MODEL_ROUNDTRIP_TEST_DSN"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	var maintainer string
	if err := db.QueryRowContext(ctx, `SELECT id::text FROM public.internal_staff WHERE status='ACTIVE' ORDER BY id LIMIT 1`).Scan(&maintainer); err != nil {
		t.Skipf("no ACTIVE internal_staff: %v", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	resolve := func(context.Context) (*sql.Tx, error) { return tx, nil }
	work, err := NewModelUnitOfWork("public", resolve, func(context.Context, *sql.Tx, supply.ModelOperation) error { return nil })
	if err != nil {
		t.Fatalf("uow: %v", err)
	}
	read, err := NewModelReadStore("public", func(ctx context.Context, run func(*sql.Tx) error) error { return run(tx) })
	if err != nil {
		t.Fatalf("read store: %v", err)
	}

	cases := []struct {
		name string
		data supply.ModelData
	}{
		{
			name: "全字段往返（price_items / sources / abilities 各至少一条）",
			data: modelRoundTripData(),
		},
		{
			name: "空数组：capacity/abilities/api_access/lifecycle 全空",
			data: supply.ModelData{
				Company: "QA", Name: "QA-空数组往返", OfficialID: "qa-roundtrip-empty", ModelType: "TEXT",
				InputModalities: []string{"TEXT"}, OutputModalities: []string{"TEXT"},
				Capacity: []supply.OfficialFact{}, Abilities: []supply.Ability{},
				APIAccess: []supply.OfficialFact{}, Lifecycle: []supply.OfficialFact{},
				Sources: []supply.Source{}, PriceItems: []supply.PriceItem{},
				CheckedAt: "2026-12-07",
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// 带微秒的时间戳：数据库存的就是微秒，纳秒部分必须在读回时被截掉而不是判不一致。
			now := time.Now().UTC().Truncate(time.Microsecond)
			var created *supply.StandardModel
			err := work.Within(ctx, func(txn supply.ModelTransaction) error {
				id, err := txn.NextID(ctx)
				if err != nil {
					return err
				}
				model, err := supply.NewStandardModel(id, maintainer, c.data, now)
				if err != nil {
					return err
				}
				created = model
				if err := txn.Create(ctx, model); err != nil {
					return err
				}
				return txn.AppendVersion(ctx, model)
			})
			if err != nil {
				t.Fatalf("create: %v", err)
			}

			got, err := read.GetModel(ctx, created.ID)
			if err != nil {
				t.Fatalf("read back: %v（写入的东西必须读得回来）", err)
			}
			if !reflect.DeepEqual(got.Data, created.Data) {
				t.Fatalf("Data 往返不一致\n写入: %+v\n读回: %+v", created.Data, got.Data)
			}
			if !got.UpdatedAt.Equal(now) || !got.CreatedAt.Equal(now) {
				t.Fatalf("时间戳应精确到微秒：now=%s created=%s updated=%s", now, got.CreatedAt, got.UpdatedAt)
			}
			// 空数组必须是「空」而不是「有内容的另一种形状」：canonicalData 会把
			// 空切片归一成 nil，读回也应当是 nil（不是 []{""} 之类）。
			emptyInput := len(c.data.Capacity) == 0 && len(c.data.Abilities) == 0 &&
				len(c.data.APIAccess) == 0 && len(c.data.Lifecycle) == 0
			if emptyInput {
				if len(got.Data.Capacity) != 0 || len(got.Data.Abilities) != 0 ||
					len(got.Data.APIAccess) != 0 || len(got.Data.Lifecycle) != 0 {
					t.Fatalf("空列表读回应为空：%+v", got.Data)
				}
				if got.Data.Capacity != nil {
					t.Fatalf("空列表应保持 nil 语义，读回 got=%#v", got.Data.Capacity)
				}
			}
			// 反向确认：刚写完的模型不会因为「快照与平面列不一致」被降级。
			if _, err := read.GetModel(ctx, created.ID); err != nil {
				t.Fatalf("写后读不应触发 ErrReadContract：%v", err)
			}
		})
	}

	// 漂移容忍：平面列被后续维护改过（快照没动），读接口必须仍能返回内容，
	// 且**状态/时间戳取列值、数据取快照值**。这正是 12-04 全量降级的场景，
	// 校验分级之后不应再判死。
	t.Run("快照与平面列漂移：仍可读，状态取列值", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		created := createModel(t, ctx, work, maintainer, modelRoundTripData(), now)
		drifted := now.Add(2 * time.Hour)
		if _, err := tx.ExecContext(ctx, `UPDATE public.standard_model
   SET status='INACTIVE', name='列上被改过的名字', updated_at=$2 WHERE id=$1`, created.ID, drifted); err != nil {
			t.Fatalf("制造漂移: %v", err)
		}
		got, err := read.GetModel(ctx, created.ID)
		if err != nil {
			t.Fatalf("快照与列不一致不应再判死，got %v", err)
		}
		if got.Status != "INACTIVE" {
			t.Fatalf("状态应取表列值，got %q", got.Status)
		}
		if !got.UpdatedAt.Equal(drifted) {
			t.Fatalf("updated_at 应取表列值 %s，got %s", drifted, got.UpdatedAt)
		}
		if got.Data.Name != created.Data.Name {
			t.Fatalf("数据应保留快照值 %q，got %q", created.Data.Name, got.Data.Name)
		}
	})

	// 反面：结构真坏的快照**必须**继续降级（放宽不能把脏数据也放过去）。
	t.Run("快照结构真坏：仍然 ErrReadContract", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		created := createModel(t, ctx, work, maintainer, modelRoundTripData(), now)
		if _, err := tx.ExecContext(ctx, `UPDATE public.standard_model_version
   SET snapshot='{"contract":"supply.standard_model","schema_version":1,"model":{"id":""}}'::jsonb
 WHERE standard_model_id=$1 AND version_no=1`, created.ID); err != nil {
			t.Fatalf("破坏快照: %v", err)
		}
		if _, err := read.GetModel(ctx, created.ID); !errors.Is(err, supply.ErrReadContract) {
			t.Fatalf("结构坏的快照应返回 ErrReadContract，got %v", err)
		}
	})
}

// createModel 在测试事务里建一个模型（Create + 版本快照），返回写入的领域对象。
//
// official_id 每次加后缀：standard_model 对 (company, official_id) 有唯一约束，
// 同一事务里建第二个模型会撞车（第一次撞车还会把整个事务打成 aborted）。
func createModel(t *testing.T, ctx context.Context, work *ModelUnitOfWork, maintainer string, data supply.ModelData, now time.Time) *supply.StandardModel {
	t.Helper()
	data.OfficialID = fmt.Sprintf("%s-%d", data.OfficialID, time.Now().UnixNano())
	var created *supply.StandardModel
	err := work.Within(ctx, func(txn supply.ModelTransaction) error {
		id, err := txn.NextID(ctx)
		if err != nil {
			return err
		}
		model, err := supply.NewStandardModel(id, maintainer, data, now)
		if err != nil {
			return err
		}
		created = model
		if err := txn.Create(ctx, model); err != nil {
			return err
		}
		return txn.AppendVersion(ctx, model)
	})
	if err != nil {
		t.Fatalf("create model: %v", err)
	}
	return created
}

// modelRoundTripData 覆盖快照里的每一类集合字段，避免「只测了标量」的假通过。
func modelRoundTripData() supply.ModelData {
	input := supply.PriceItem{
		ItemKey: "prompt_cache_miss_tokens_t1_usd", Label: "非缓存输入", TaskType: "TEXT_INPUT",
		Amount: "2.00000000", Currency: "USD", UnitCode: "TOKEN", UnitQuantity: "1000000",
		Condition: "默认档位", SourceURL: "https://vendor.example/pricing",
		Dimensions: map[string]string{"period": "基础价"},
	}
	output := input
	output.ItemKey = "completion_tokens_t1_usd"
	output.Label = "输出"
	output.TaskType = "TEXT_OUTPUT"
	output.Amount = "8.00000000"
	return supply.ModelData{
		Company: "QA 厂商", Name: "QA-写后读往返", OfficialID: "qa-roundtrip-full", ModelType: "TEXT",
		InputModalities: []string{"TEXT", "IMAGE"}, OutputModalities: []string{"TEXT"},
		Capacity:   []supply.OfficialFact{{Key: "context_window", Label: "上下文长度", Value: "128000", Disclosure: "DISCLOSED"}},
		Abilities:  []supply.Ability{{Key: "tool_call", State: "SUPPORTED", Description: "支持函数调用"}},
		APIAccess:  []supply.OfficialFact{{Key: "openai_compatible", Value: "OpenAI 兼容", Disclosure: "DISCLOSED"}},
		Lifecycle:  []supply.OfficialFact{{Key: "released_at", Value: "2026-01-01", Disclosure: "DISCLOSED"}},
		Sources:    []supply.Source{{Label: "官方定价", URL: "https://vendor.example/pricing", Kind: "OFFICIAL_PRICING"}},
		PriceItems: []supply.PriceItem{input, output},
		CheckedAt:  "2026-12-07",
	}
}
