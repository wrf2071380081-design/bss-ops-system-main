package supply

import (
	"context"
	"errors"
	"testing"
	"time"
)

type stateFixture struct {
	record                  ResourceRecord
	effects                 []ResourceStateEffect
	failEffects, failCommit bool
	pendingPlan             bool
	planReadError           error
}

func (f *stateFixture) WithinResourceState(ctx context.Context, fn func(ResourceStateTransaction) error) error {
	copy := *f
	r := *f.record.Resource
	copy.record.Resource = &r
	copy.effects = append([]ResourceStateEffect{}, f.effects...)
	if err := fn(&copy); err != nil {
		return err
	}
	if f.failCommit {
		return errors.New("commit failed")
	}
	*f = copy
	return nil
}
func (f *stateFixture) ResourceStateForUpdate(context.Context, string) (*ResourceRecord, error) {
	return &f.record, nil
}
func (f *stateFixture) HasPendingStatePlan(context.Context, string) (bool, error) {
	return f.pendingPlan, f.planReadError
}

func TestDirectResourceStateCannotBypassPendingPlan(t *testing.T) {
	for _, kind := range []string{"pending", "unavailable"} {
		t.Run(kind, func(t *testing.T) {
			f := offlineStore()
			f.pendingPlan = kind == "pending"
			if kind == "unavailable" {
				f.planReadError = ErrDependencyUnavailable
			}
			result, err := NewResourceStateService(f, nil).Change(context.Background(), stateMeta(), stateCommand())
			if err == nil || result != nil || f.record.Resource.State != "ADMITTED" || f.record.Resource.Revision != 2 || len(f.effects) != 0 {
				t.Fatalf("bypassed plan: %+v %v", f, err)
			}
			if kind == "pending" && !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("expected conflict: %v", err)
			}
			if kind == "unavailable" && !errors.Is(err, ErrDependencyUnavailable) {
				t.Fatalf("must fail closed: %v", err)
			}
		})
	}
}
func (f *stateFixture) UpdateResourceState(_ context.Context, r *Resource, expected uint64) error {
	if f.record.Resource.Revision != expected {
		return ErrRevisionConflict
	}
	copy := *r
	f.record.Resource = &copy
	return nil
}
func (f *stateFixture) AppendResourceStateEffect(_ context.Context, e ResourceStateEffect) error {
	if f.failEffects {
		return errors.New("notice/log/outbox failed")
	}
	f.effects = append(f.effects, e)
	return nil
}
func offlineStore() *stateFixture {
	return &stateFixture{record: ResourceRecord{Resource: &Resource{ID: "11", BuyerID: "7", Region: "CN", State: "ADMITTED", Revision: 2, EverAdmitted: true, TargetVersion: 4, LatestReportID: "51", UpdatedAt: modelNow}}}
}
func stateMeta() WriteMeta {
	return WriteMeta{ActorID: "7", Reason: "供应维护", RequestID: "trace"}
}
func stateCommand() ResourceStateCommand {
	return ResourceStateCommand{ResourceID: "11", ExpectedRevision: 2, Action: "OFFLINE", ExternalConfirmed: true, CompletionNote: "已在国内平台完成下架"}
}
func TestResourceOfflineRecordsActualStateAndPendingImpact(t *testing.T) {
	f := offlineStore()
	now := modelNow.Add(time.Hour)
	result, err := NewResourceStateService(f, func() time.Time { return now }).Change(context.Background(), stateMeta(), stateCommand())
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "OFFLINE" || result.Revision != 3 || !result.EverAdmitted || result.TargetVersion != 4 || result.LatestReportID != "51" || len(f.effects) != 1 {
		t.Fatalf("bad state %+v", result)
	}
	e := f.effects[0]
	if e.EventType != "RESOURCE_OFFLINED" || e.AffectedStatus != "PENDING" || e.Before.State != "ADMITTED" || e.After.State != "OFFLINE" || e.CompletionNote == "" {
		t.Fatalf("incomplete effects %+v", e)
	}
	result.State = "ADMITTED"
	if f.record.Resource.State != "OFFLINE" {
		t.Fatal("aliased state")
	}
}
func TestResourceStateRejectsUnauthorizedUnconfirmedAndStale(t *testing.T) {
	for _, kind := range []string{"actor", "confirm", "note", "revision", "never", "pending", "repeat", "admit"} {
		t.Run(kind, func(t *testing.T) {
			f := offlineStore()
			meta := stateMeta()
			cmd := stateCommand()
			switch kind {
			case "actor":
				meta.ActorID = "8"
			case "confirm":
				cmd.ExternalConfirmed = false
			case "note":
				cmd.CompletionNote = " "
			case "revision":
				cmd.ExpectedRevision = 1
			case "never":
				f.record.Resource.EverAdmitted = false
			case "pending":
				f.record.Resource.State = "PENDING_ACCESS"
			case "repeat":
				f.record.Resource.State = "OFFLINE"
			case "admit":
				cmd.Action = "ADMIT"
			}
			before := *f.record.Resource
			r, err := NewResourceStateService(f, nil).Change(context.Background(), meta, cmd)
			if err == nil || r != nil || *f.record.Resource != before || len(f.effects) != 0 {
				t.Fatalf("partial change %+v %v", f, err)
			}
		})
	}
}
func TestResourceStateEffectsAndCommitFailureRollback(t *testing.T) {
	for _, kind := range []string{"effects", "commit"} {
		t.Run(kind, func(t *testing.T) {
			f := offlineStore()
			f.failEffects = kind == "effects"
			f.failCommit = kind == "commit"
			r, err := NewResourceStateService(f, nil).Change(context.Background(), stateMeta(), stateCommand())
			if err == nil || r != nil || f.record.Resource.Revision != 2 || len(f.effects) != 0 {
				t.Fatalf("partial success %+v %v", f, err)
			}
		})
	}
}
func TestResourceOnlineFailsClosedWithoutCurrentReadiness(t *testing.T) {
	f := offlineStore()
	f.record.Resource.State = "OFFLINE"
	cmd := stateCommand()
	cmd.Action = "ONLINE"
	r, err := NewResourceStateService(f, nil).Change(context.Background(), stateMeta(), cmd)
	if err == nil || r != nil || f.record.Resource.State != "OFFLINE" || len(f.effects) != 0 {
		t.Fatalf("online without facts %+v %v", f, err)
	}
}

// 只列真正会拦上线的因素：标准模型核验在 2026-11-25 已改为"提示不阻断"（见
// TestResourceSnapshotWarnsUnverifiedModelInsteadOfBlocking），所以这里不再包含 model。
func TestResourceOnlineRechecksModelConfigAndOwnEvidence(t *testing.T) {
	for _, kind := range []string{"ready", "config", "report", "target"} {
		t.Run(kind, func(t *testing.T) {
			record := resourceRecord(t, "11", "21", "31", "CN", "0.68")
			record.Resource.State = "OFFLINE"
			record.Resource.BuyerID = "7"
			record.Resource.Revision = 2
			switch kind {
			case "config":
				record.Config.ConfirmedRevision = 0
			case "report":
				// 压力测试不再作为拦截条件（平台不给结论），改用连通性表达"报告不合格"。
				record.Report.ConnectivityPassed = false
			case "target":
				record.Resource.TargetVersion++
			}
			f := &stateFixture{record: *record}
			cmd := stateCommand()
			cmd.Action = "ONLINE"
			r, err := NewResourceStateService(f, nil).Change(context.Background(), stateMeta(), cmd)
			if kind == "ready" || kind == "model" {
				if err != nil || r == nil || r.State != "ADMITTED" || r.Revision != 3 || len(f.effects) != 1 || f.effects[0].EventType != "RESOURCE_ONLINED" {
					t.Fatalf("failed ready online %+v %v", f, err)
				}
				if kind == "model" {
					snapshot, snapshotErr := BuildResourceSnapshot(&f.record)
					if snapshotErr != nil || !snapshot.QuoteReadiness.Eligible || len(snapshot.QuoteReadiness.Warnings) != 1 || snapshot.QuoteReadiness.Warnings[0] != "MODEL_NOT_READY" {
						t.Fatalf("model readiness must remain a warning: %+v %v", snapshot, snapshotErr)
					}
				}
			} else if err == nil || r != nil || f.record.Resource.State != "OFFLINE" || len(f.effects) != 0 {
				t.Fatalf("ignored blocker %s %+v %v", kind, f, err)
			}
		})
	}
}
