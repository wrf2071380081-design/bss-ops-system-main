package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
)

// StartCaptureDispatcher runs only with a dedicated outbound credential.
// Shutdown interrupts local work, leaving accepted tasks available to resume.
func StartCaptureDispatcher(parent context.Context, db *sql.DB, deps *SupplyDeps, log *zap.Logger) func() {
	agent := deps.captureExecutionAgent()
	if agent == nil {
		log.Warn("capture dispatch disabled: configure Agent origin and a separate execution token")
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	store := captureStore{db: db, deps: deps}
	done := make(chan struct{})
	go func() {
		defer close(done)
		store.dispatch(ctx, agent, log)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (s captureStore) dispatch(ctx context.Context, agent *captureAssistant, log *zap.Logger) {
	slots := make(chan struct{}, 2)
	var active sync.WaitGroup
	defer active.Wait()
	var refresh time.Time
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case slots <- struct{}{}:
		}
		read, cancel := context.WithTimeout(ctx, 30*time.Second)
		execution, err := s.nextExecution(read, agent, &refresh)
		cancel()
		if err != nil || execution == nil {
			<-slots
			delay := 2 * time.Second
			if err != nil && ctx.Err() == nil {
				log.Warn("capture dispatch unavailable", zap.Error(err))
				delay = 15 * time.Second
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			continue
		}
		active.Add(1)
		go func(e captureExecution) {
			defer active.Done()
			defer func() { <-slots }()
			if err := s.runExecution(ctx, agent, e); err != nil && ctx.Err() == nil {
				log.Warn("capture dispatch interrupted", zap.String("attempt", e.Attempt), zap.Error(err))
			}
		}(*execution)
	}
}

// Prefer a frozen attempt over claiming new work. FOR UPDATE SKIP LOCKED
// keeps multiple BSS replicas from concurrently polling the same job.
func (s captureStore) nextExecution(ctx context.Context, agent *captureAssistant, refresh *time.Time) (*captureExecution, error) {
	var raw []byte
	var batch, vendor, attempt string
	err := s.db.QueryRowContext(ctx, `WITH next AS (
		SELECT batch_id,vendor FROM model_catalog.capture_jobs
		WHERE status='RUNNING' AND lease_until<=clock_timestamp() AND snapshot ? '_execution'
		ORDER BY lease_until LIMIT 1 FOR UPDATE SKIP LOCKED
	) UPDATE model_catalog.capture_jobs j SET lease_until=clock_timestamp()+interval '30 seconds'
	FROM next WHERE (j.batch_id,j.vendor)=(next.batch_id,next.vendor)
	RETURNING j.batch_id::text,j.vendor,j.attempt::text,j.snapshot->'_execution'`).Scan(&batch, &vendor, &attempt, &raw)
	if err == nil {
		var e captureExecution
		if json.Unmarshal(raw, &e) != nil || e.BatchID != batch || e.Vendor != vendor || e.Attempt != attempt {
			return nil, errCaptureInvalid
		}
		return &e, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	// Refresh the vendor registry even on a new, empty installation.
	if time.Now().Before(*refresh) {
		var pending bool
		err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM model_catalog.capture_jobs
			WHERE status='QUEUED' OR (status='RUNNING' AND lease_until<=clock_timestamp() AND snapshot->'_execution' IS NULL))`).Scan(&pending)
		if err != nil || !pending {
			return nil, err
		}
	}
	caps, capabilityErr := agent.capabilities(ctx)
	if capabilityErr != nil {
		caps = captureCapabilities{}
	}
	job, err := s.claimVendor(ctx, caps.Vendors, captureClaimOptions{
		supportsVendorSources: caps.SupportsVendorSources, dispatch: true, expiredOnly: errors.Is(capabilityErr, errCaptureBackoff),
	})
	if err != nil {
		return nil, err
	}
	if capabilityErr == nil {
		*refresh = time.Now().Add(time.Minute)
	}
	if job == nil {
		return nil, capabilityErr
	}
	e := captureExecution{BatchID: job.BatchID, Vendor: job.Vendor, Attempt: job.Attempt, Endpoint: agent.endpoint,
		Deadline: time.Now().Add(8 * time.Minute), Body: captureJSON(map[string]any{"protocol": captureExecutionProtocol, "job": job})}
	if capabilityErr != nil {
		e.Failure = "无法获取采集服务能力：" + capabilityErr.Error()
	} else if job.VendorSource == nil && !slices.ContainsFunc(caps.Vendors, func(v captureVendor) bool { return v.ID == job.Vendor }) {
		e.Failure = "采集服务不支持该厂商"
	}
	// Optional hints are resolved after claim. No request can leave BSS until
	// the full body is durable and the attempt has been rechecked.
	res, err := s.db.ExecContext(ctx, `UPDATE model_catalog.capture_jobs
		SET snapshot=jsonb_set(coalesce(snapshot,'{}'::jsonb),'{_execution}',$4::jsonb),
			lease_until=clock_timestamp()+interval '30 seconds'
		WHERE batch_id=$1 AND vendor=$2 AND attempt=$3 AND status='RUNNING' AND snapshot->'_execution' IS NULL`,
		e.BatchID, e.Vendor, e.Attempt, captureJSON(e))
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, errCaptureStale
	}
	return &e, nil
}

func (s captureStore) runExecution(parent context.Context, agent *captureAssistant, e captureExecution) error {
	ctx, stop := context.WithCancel(parent)
	defer stop()
	// A lease protects polling. The immutable deadline bounds the entire
	// attempt across process restarts, including HTTP retries and paging.
	go func() {
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				res, err := s.db.ExecContext(ctx, `UPDATE model_catalog.capture_jobs
					SET lease_until=clock_timestamp()+interval '30 seconds'
					WHERE batch_id=$1 AND vendor=$2 AND attempt=$3 AND status='RUNNING'`, e.BatchID, e.Vendor, e.Attempt)
				if err != nil {
					stop()
					return
				}
				if n, _ := res.RowsAffected(); n != 1 {
					stop()
					return
				}
			}
		}
	}()
	fail := func(summary string) error {
		return s.deliver(ctx, captureDelivery{BatchID: e.BatchID, Vendor: e.Vendor, Attempt: e.Attempt,
			Status: "FAILED", Summary: summary, Snapshot: json.RawMessage(`{"failure":{"category":"DELIVERY_REJECTED","retryable":false}}`)})
	}
	if e.Endpoint != agent.endpoint {
		return fail("采集服务地址已更改，本次任务未转发")
	}
	if e.Failure != "" {
		return fail(e.Failure)
	}
	if len(e.Body) > 8<<20 {
		return fail("采集任务超过服务请求大小限制")
	}
	attempt, cancel := context.WithDeadline(ctx, e.Deadline)
	defer cancel()
	delay, count := time.Duration(0), -1
	for attempt.Err() == nil {
		if delay > 0 {
			select {
			case <-attempt.Done():
				continue
			case <-time.After(delay):
			}
		}
		state, err := agent.pollExecution(attempt, e)
		if err == nil && !e.Accepted {
			res, saveErr := s.db.ExecContext(attempt, `UPDATE model_catalog.capture_jobs
				SET snapshot=jsonb_set(snapshot,'{_execution,accepted}','true'::jsonb)
				WHERE batch_id=$1 AND vendor=$2 AND attempt=$3 AND status='RUNNING'`, e.BatchID, e.Vendor, e.Attempt)
			if saveErr != nil {
				return saveErr
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return errCaptureStale
			}
			e.Accepted = true
		}
		if err == nil {
			switch state.Status {
			case "CANCELLED":
				return fail("采集任务已取消")
			case "QUEUED", "RUNNING":
				if state.Status == "RUNNING" && count != state.Count {
					count = state.Count
					summary := "正在核对官方资料"
					if count > 0 {
						summary = fmt.Sprintf("已发现 %d 个型号，", count) + summary
					}
					if err := s.deliver(attempt, captureDelivery{BatchID: e.BatchID, Vendor: e.Vendor, Attempt: e.Attempt,
						Status: "ENRICHING", Summary: summary}); err != nil {
						return err
					}
				}
				delay = 2 * time.Second
				continue
			default:
				var result captureDelivery
				result, err = agent.executionResult(attempt, e, state)
				if err == nil {
					err = s.deliver(attempt, result)
					// A malformed model can also fail PostgreSQL JSON conversion
					// (SQLSTATE class 22). Retrying the same pages cannot repair it.
					var pgErr *pgconn.PgError
					if errors.Is(err, errCaptureInvalid) || (errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "22")) {
						return fail("采集结果格式错误，未保存候选资料")
					}
					return err
				}
			}
		}
		if !errors.Is(err, errCaptureBackoff) {
			return fail(err.Error())
		}
		delay = min(20*time.Second, max(2*time.Second, 2*delay))
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	cancelCtx, end := context.WithTimeout(ctx, 5*time.Second)
	defer end()
	_, _ = agent.executionRequest(cancelCtx, http.MethodPost, e.path()+"/cancel", "{}", nil, 0)
	return fail("采集任务超时，已停止等待结果")
}
