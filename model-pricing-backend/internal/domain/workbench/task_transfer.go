package workbench

import (
	"context"
	"errors"
)

var (
	ErrTransferForbidden   = errors.New("task transfer forbidden")
	ErrTransferUnavailable = errors.New("task no longer transferable")
	ErrTransferRecipient   = errors.New("invalid task recipient")
	ErrTransferChanged     = errors.New("task transfer scope changed")
)

type TaskTransferItem struct {
	ID     int64  `json:"id"`
	Label  string `json:"label"`
	Status string `json:"status"`
}

type TaskTransferPreview struct {
	AssigneeID    int64              `json:"assignee_id"`
	AssigneeName  string             `json:"assignee_name"`
	RecipientName string             `json:"recipient_name"`
	Items         []TaskTransferItem `json:"items"`
	Version       string             `json:"version"`
}

type TaskTransferRequest struct {
	NodeID      int64
	ActorID     int64
	AssigneeID  int64
	RecipientID int64
	Version     string
	RequestID   string
}

type TaskTransferStore interface {
	TransferTask(context.Context, TaskTransferRequest) (*TaskTransferPreview, error)
}

func (s *InboxService) TransferTask(ctx context.Context, req TaskTransferRequest) (*TaskTransferPreview, error) {
	store, ok := s.store.(TaskTransferStore)
	if !ok {
		return nil, ErrTransferUnavailable
	}
	return store.TransferTask(ctx, req)
}
