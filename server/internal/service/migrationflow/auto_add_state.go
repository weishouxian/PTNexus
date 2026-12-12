package migrationflow

import (
	"strings"
	"time"

	"github.com/pt-nexus/server/internal/repository"
	processingshared "github.com/pt-nexus/server/internal/service/processing/shared"
)

// autoAddRetryBackoffMinutes 是自动补偿的退避阶梯（单位分钟）。
// 数组长度即「自动补偿最多执行几次」：发布时失败 → 30 分钟后再试 → 1 小时 → 3 小时 → 6 小时，
// 累计约 10.5 小时仍失败就置为 abandoned，交给人工处理。
// 想改档位只改这里，别在别处硬编码次数。
var autoAddRetryBackoffMinutes = []int{30, 60, 180, 360}

// autoAddRetryMaxAttempts 返回自动补偿的最大执行次数（= 退避阶梯长度）。
func autoAddRetryMaxAttempts() int {
	return len(autoAddRetryBackoffMinutes)
}

// autoAddRetryDelay 返回第 attempt 次失败后应等待的时长。
// 参数/返回：attempt 为已执行次数（从 1 开始，对应 attempts 字段写入后的值）；返回冷却时长。
// 失败场景：无（越界时取最后一档）。
// 副作用：无。
func autoAddRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	index := attempt - 1
	if index >= len(autoAddRetryBackoffMinutes) {
		index = len(autoAddRetryBackoffMinutes) - 1
	}
	return time.Duration(autoAddRetryBackoffMinutes[index]) * time.Minute
}

// formatPublishLogTime 把时间格式化成 publish_logs 使用的字符串格式。
// 参数/返回：t 为时间；返回 "2006-01-02 15:04:05" 文本。
// 失败场景：无。
// 副作用：无。
func formatPublishLogTime(t time.Time) string {
	return t.Format("2006-01-02 15:04:05")
}

// resolveAutoAddCompensationState 依据发布返回的 auto_add_result 计算补偿状态列。
// 参数/返回：result 为发布链路返回体；返回状态（见 repository.AutoAddStatus*）、失败原因、下次补偿时间。
// 失败场景：无（缺字段时返回「未涉及」）。
// 副作用：无。
//
// 判定口径：
//   - auto_add_executed=false（用户没开自动加种 / 候选申请）→ 未涉及，不进补偿；
//   - success=true 且 existed_verified=true → shared（下载器里本来就有同 hash 任务，真辅种）；
//   - success=true → ok；
//   - success=false → failed，并给出 30 分钟后的首次补偿时间。
//
// ⚠️ 历史记录里的 success=true 可能是「假阳性」（旧版拿补标签成功当存在证据），
// 这里不做回溯修正 —— 存量数据由一次性清单单独核对，不在发布链路上猜。
func resolveAutoAddCompensationState(result map[string]any) (string, string, *string) {
	if len(result) == 0 {
		return repository.AutoAddStatusNone, "", nil
	}
	raw, hasResult := result["auto_add_result"]
	addResult, ok := raw.(map[string]any)
	if !hasResult || !ok || addResult == nil {
		return repository.AutoAddStatusNone, "", nil
	}
	// 「自动添加已跳过」是配置缺失（没选下载器/没注册回调），不是加种失败，不进补偿队列。
	if !processingshared.ToBool(result["auto_add_executed"]) {
		return repository.AutoAddStatusNone, "", nil
	}

	if processingshared.ToBool(addResult["success"]) {
		if processingshared.ToBool(addResult["already_exists"]) && processingshared.ToBool(addResult["existed_verified"]) {
			return repository.AutoAddStatusShared, "", nil
		}
		return repository.AutoAddStatusOK, "", nil
	}

	message := strings.TrimSpace(processingshared.ToString(addResult["message"], ""))
	if message == "" {
		message = "添加到下载器失败"
	}
	next := formatPublishLogTime(time.Now().Add(autoAddRetryDelay(1)))
	return repository.AutoAddStatusFailed, message, &next
}

// publishResultAwaitingAdd 判断「站点发布成功、但自动加入下载器失败」，即进度页要显示的「待加种」。
// 参数/返回：result 为发布链路返回体；返回是否需要待加种、失败原因。
// 失败场景：无（字段缺失按未加种处理）。
// 副作用：无。
//
// 口径与加种补偿完全一致（auto_add_executed=true 且 auto_add_result.success=false），
// 额外要求有两条：
//   - 发布本身成功 —— 发布失败的任务留在「发布失败」，不该混进待加种；
//   - 不是「目标站点已存在」（is_existing_torrent=true）—— 别站早就发过、自己没上传，
//     这条记录的状态是「已存在」；待加种只描述「自己发出来的种子没进下载器」。
func publishResultAwaitingAdd(result map[string]any) (bool, string) {
	if !processingshared.ToBool(result["success"]) {
		return false, ""
	}
	if processingshared.ToBool(result["is_existing_torrent"]) {
		return false, ""
	}
	status, message, _ := resolveAutoAddCompensationState(result)
	if status != repository.AutoAddStatusFailed {
		return false, ""
	}
	return true, message
}

// resolveAutoAddStateFromReAdd 依据「重新添加到下载器」的返回体计算状态。
// 参数/返回：addResult 为 AddToDownloader 的返回；返回状态、失败原因、下次补偿时间。
// 失败场景：无。
// 副作用：无。
//
// 与发布链路共用同一套口径，唯一差别：这里不再看 auto_add_executed（重试本身就是一次执行）。
func resolveAutoAddStateFromReAdd(addResult map[string]any) (string, string, *string) {
	if len(addResult) == 0 {
		return repository.AutoAddStatusNone, "", nil
	}
	if processingshared.ToBool(addResult["success"]) {
		if processingshared.ToBool(addResult["already_exists"]) && processingshared.ToBool(addResult["existed_verified"]) {
			return repository.AutoAddStatusShared, "", nil
		}
		return repository.AutoAddStatusOK, "", nil
	}
	message := strings.TrimSpace(processingshared.ToString(addResult["message"], ""))
	if message == "" {
		message = "添加到下载器失败"
	}
	next := formatPublishLogTime(time.Now().Add(autoAddRetryDelay(1)))
	return repository.AutoAddStatusFailed, message, &next
}
