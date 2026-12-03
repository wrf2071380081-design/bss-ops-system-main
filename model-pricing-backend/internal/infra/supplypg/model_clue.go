package supplypg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"model_bss/internal/domain/supply"
)

// ModelClueStore 记录运营提交的「补充资料线索」。
//
// 线索不是对模型资料的直接修改：它只落一条可回查的记录（涉及哪部分资料、
// 官方资料链接、补充说明），由采集/核验环节去消费。这样运营可以随时补充，
// 又不会绕过官方资料核验直接改有效事实。
type ModelClueStore struct {
	db     *sql.DB
	schema string
}

func NewModelClueStore(db *sql.DB, schema string) (*ModelClueStore, error) {
	if db == nil || !modelSchemaName.MatchString(schema) {
		return nil, errors.New("model clue store: invalid database or schema")
	}
	return &ModelClueStore{db: db, schema: schema}, nil
}

func (s *ModelClueStore) table(name string) string { return s.schema + "." + name }

// Append 写一条线索记录。links 里的 URL 会被去重并 trim。
func (s *ModelClueStore) Append(ctx context.Context, modelID, actorID, scope string, links []string, note, requestID string) error {
	if s == nil || s.db == nil {
		return supply.ErrDependencyUnavailable
	}
	if !modelIdentity(modelID) || !modelIdentity(actorID) {
		return supply.ErrForbidden
	}
	scope = strings.TrimSpace(scope)
	note = strings.TrimSpace(note)
	if scope == "" {
		return supply.ErrReadContract
	}
	clean := make([]string, 0, len(links))
	seen := make(map[string]struct{}, len(links))
	for _, link := range links {
		link = strings.TrimSpace(link)
		if link == "" {
			continue
		}
		if !strings.HasPrefix(link, "http://") && !strings.HasPrefix(link, "https://") {
			return supply.ErrReadContract
		}
		if _, ok := seen[link]; ok {
			continue
		}
		seen[link] = struct{}{}
		clean = append(clean, link)
	}
	if len(clean) == 0 && note == "" {
		// 既没有链接也没有说明，就是空提交，不记录。
		return supply.ErrReadContract
	}
	var exists int
	if err := s.db.QueryRowContext(ctx,
		"SELECT 1 FROM "+s.table("standard_model")+" WHERE id = $1", modelID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return supply.ErrNotFound
		}
		return fmt.Errorf("check model: %w", err)
	}
	payload, err := json.Marshal(map[string]any{
		"scope": scope,
		"links": clean,
		"note":  note,
	})
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO `+s.table("operation_log")+`
(entity_type, entity_id, action, operator_id, operator_name_snapshot, "after", reason, request_id, created_at)
VALUES ('standard_model', $1, 'CLUE_ADD', $2,
        (SELECT name FROM `+s.table("internal_staff")+` WHERE id = $2), $3::jsonb, $4, NULLIF($5, ''), $6)`,
		modelID, actorID, string(payload), note, requestID, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("append model clue: %w", err)
	}
	return nil
}
