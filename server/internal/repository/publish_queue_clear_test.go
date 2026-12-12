package repository

import (
	"fmt"
	"testing"
)

// TestClearFinishedTasksKeepsPending 校验清空已结束后：只删终态，待发布与在途全部保留。
func TestClearFinishedTasksKeepsPending(t *testing.T) {
	repo := newPublishQueueTestRepo(t)

	statuses := []string{
		PublishQueueStatusQueued,
		PublishQueueStatusDispatched,
		PublishQueueStatusRunning,
		PublishQueueStatusSuccess,
		PublishQueueStatusSuccess,
		PublishQueueStatusFailed,
		PublishQueueStatusCancelled,
		PublishQueueStatusExists,
		PublishQueueStatusAwaitingAdd,
	}
	for i, status := range statuses {
		task := PublishQueueTask{
			GroupID:    "g1",
			Status:     status,
			TargetSite: fmt.Sprintf("站%d", i),
			CreatedAt:  "2026-11-10 20:00:00",
			UpdatedAt:  "2026-11-10 20:00:00",
		}
		if err := repo.store.DB.Create(&task).Error; err != nil {
			t.Fatalf("insert task failed: %v", err)
		}
	}

	deleted, err := repo.ClearFinishedTasks()
	if err != nil {
		t.Fatalf("clear failed: %v", err)
	}
	if deleted != 5 {
		t.Fatalf("expected 5 deleted rows (success×2/failed/cancelled/exists), got %d", deleted)
	}

	var remain []PublishQueueTask
	if err := repo.store.DB.Table("publish_queue_tasks").Order("id").Find(&remain).Error; err != nil {
		t.Fatalf("query remain failed: %v", err)
	}
	// 待加种（awaiting_add）不在终态白名单里：它还要等补偿/人工补加种，清空不能删。
	if len(remain) != 4 {
		t.Fatalf("expected 4 remaining rows, got %d", len(remain))
	}
	want := []string{
		PublishQueueStatusQueued,
		PublishQueueStatusDispatched,
		PublishQueueStatusRunning,
		PublishQueueStatusAwaitingAdd,
	}
	for i, status := range want {
		if remain[i].Status != status {
			t.Fatalf("remaining[%d] status = %q, want %q", i, remain[i].Status, status)
		}
	}
}

// TestClearFinishedTasksOnEmptyTable 校验空表清空返回 0 且不报错。
func TestClearFinishedTasksOnEmptyTable(t *testing.T) {
	repo := newPublishQueueTestRepo(t)
	deleted, err := repo.ClearFinishedTasks()
	if err != nil {
		t.Fatalf("clear on empty table failed: %v", err)
	}
	if deleted != 0 {
		t.Fatalf("expected 0 deleted rows, got %d", deleted)
	}
}
