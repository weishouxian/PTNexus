package migrationflow

import (
	"testing"
	"time"

	"github.com/pt-nexus/server/internal/repository"
)

// insertGroupTask 写入一条指定批次/下载器/计划时间的待发布任务，返回其 id。
func insertGroupTask(t *testing.T, repo *repository.PublishQueueRepository, groupID, downloaderID, targetSite, scheduledAt string) int64 {
	t.Helper()
	value := scheduledAt
	task := repository.PublishQueueTask{
		GroupID:      groupID,
		Status:       repository.PublishQueueStatusQueued,
		DownloaderID: downloaderID,
		TargetSite:   targetSite,
		CreatedAt:    scheduledAt,
		UpdatedAt:    scheduledAt,
		ScheduledAt:  &value,
		NextRunAt:    &value,
	}
	if err := repo.DB().Create(&task).Error; err != nil {
		t.Fatalf("写入队列任务失败: %v", err)
	}
	return task.ID
}

// readTask 读取任务当前计划时间（scheduled_at / next_run_at）。
func readTask(t *testing.T, repo *repository.PublishQueueRepository, id int64) repository.PublishQueueTask {
	t.Helper()
	task, ok, err := repo.FindTaskByID(id)
	if err != nil || !ok || task == nil {
		t.Fatalf("读取任务失败 id=%d ok=%v err=%v", id, ok, err)
	}
	return *task
}

// TestPromoteNextQueuedSiteInGroup 目标站点「已存在」后，同一批次的下一个站点被提前到当前时间，
// 其它批次与后续波次不受影响。
func TestPromoteNextQueuedSiteInGroup(t *testing.T) {
	svc, repo := newAppendBaseTestService(t)
	now := time.Now()
	layout := repository.PublishQueueTimeLayout

	currentID := insertGroupTask(t, repo, "g1", "dl1", "当前站", now.Add(-time.Minute).Format(layout))
	nextID := insertGroupTask(t, repo, "g1", "dl1", "下一站", now.Add(10*time.Minute).Format(layout))
	laterID := insertGroupTask(t, repo, "g1", "dl1", "再下一站", now.Add(20*time.Minute).Format(layout))
	otherID := insertGroupTask(t, repo, "g2", "dl1", "别批次站", now.Add(6*time.Minute).Format(layout))
	laterBefore := *readTask(t, repo, laterID).ScheduledAt
	otherBefore := *readTask(t, repo, otherID).ScheduledAt

	svc.promoteNextQueuedSiteInGroup(repository.PublishQueueTask{ID: currentID, GroupID: "g1", DownloaderID: "dl1"})

	next := readTask(t, repo, nextID)
	if next.ScheduledAt == nil || next.NextRunAt == nil {
		t.Fatalf("下一站任务的计划时间不应被清空")
	}
	promotedAt, err := time.ParseInLocation(layout, *next.ScheduledAt, time.Local)
	if err != nil {
		t.Fatalf("解析计划时间失败: %v", err)
	}
	if promotedAt.After(time.Now().Add(time.Minute)) {
		t.Fatalf("下一站任务未被提前: scheduled_at=%s", *next.ScheduledAt)
	}
	if *next.NextRunAt != *next.ScheduledAt {
		t.Fatalf("next_run_at 应与 scheduled_at 同步: %s vs %s", *next.NextRunAt, *next.ScheduledAt)
	}

	if got := *readTask(t, repo, laterID).ScheduledAt; got != laterBefore {
		t.Fatalf("同批次后续波次不应被改动: got=%s want=%s", got, laterBefore)
	}
	if got := *readTask(t, repo, otherID).ScheduledAt; got != otherBefore {
		t.Fatalf("其它批次任务不应被改动: got=%s want=%s", got, otherBefore)
	}
}

// TestPromoteNextQueuedSiteInGroupWithoutSibling 批次里没有其它待发布站点时安全返回。
func TestPromoteNextQueuedSiteInGroupWithoutSibling(t *testing.T) {
	svc, repo := newAppendBaseTestService(t)
	now := time.Now()
	singleID := insertGroupTask(t, repo, "solo", "dl1", "唯一站", now.Add(10*time.Minute).Format(repository.PublishQueueTimeLayout))

	svc.promoteNextQueuedSiteInGroup(repository.PublishQueueTask{ID: singleID, GroupID: "solo", DownloaderID: "dl1"})
}

// TestPromoteNextQueuedSiteInGroupKeepsDueTask 下一站点本来就已经到点时不改时间（保持 FIFO 原顺序）。
func TestPromoteNextQueuedSiteInGroupKeepsDueTask(t *testing.T) {
	svc, repo := newAppendBaseTestService(t)
	now := time.Now()
	layout := repository.PublishQueueTimeLayout
	due := now.Add(-5 * time.Minute).Format(layout)

	currentID := insertGroupTask(t, repo, "g1", "dl1", "当前站", due)
	dueID := insertGroupTask(t, repo, "g1", "dl1", "到点站", due)

	site, err := repo.PromoteNextQueuedTaskInGroup("g1", "dl1", currentID, now)
	if err != nil {
		t.Fatalf("提前任务失败: %v", err)
	}
	if site != "到点站" {
		t.Fatalf("应返回下一站点名: got=%q", site)
	}
	if got := *readTask(t, repo, dueID).ScheduledAt; got != due {
		t.Fatalf("已到点任务的时间不应被改写: got=%s want=%s", got, due)
	}
	svc.promoteNextQueuedSiteInGroup(repository.PublishQueueTask{ID: currentID, GroupID: "g1", DownloaderID: "dl1"})
}
