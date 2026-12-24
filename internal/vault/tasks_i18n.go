package vault

import (
	"fmt"
	"strings"
	"time"
)

// Lang is a user interface language. The bot and management UI share the same
// stable codes so persisted preferences survive upgrades.
type Lang string

const (
	LangHans Lang = "zh-hans"
	LangHant Lang = "zh-hant"
	LangEN   Lang = "en"
)

// MatchLanguage maps a Telegram language_code to a supported language.
func MatchLanguage(code string) Lang {
	c := strings.ToLower(strings.TrimSpace(code))
	switch {
	case strings.HasPrefix(c, "zh-hant"), strings.HasPrefix(c, "zh-tw"), strings.HasPrefix(c, "zh-hk"), strings.HasPrefix(c, "zh-mo"):
		return LangHant
	case strings.HasPrefix(c, "zh"):
		return LangHans
	default:
		return LangEN
	}
}

// ParseLanguage parses an explicit /language argument.
func ParseLanguage(s string) (Lang, bool) {
	c := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "_", "-")
	switch c {
	case "zh", "zh-hans", "zh-cn", "zh-sg", "sc", "chs", "简", "简体", "简中", "简体中文":
		return LangHans, true
	case "zh-hant", "zh-tw", "zh-hk", "zh-mo", "tc", "cht", "繁", "繁體", "繁体", "繁中", "繁體中文", "繁体中文":
		return LangHant, true
	case "en", "english", "英文", "英语", "英語":
		return LangEN, true
	}
	return LangEN, false
}

func langName(l Lang) string {
	switch l {
	case LangHans:
		return "简体中文"
	case LangHant:
		return "繁體中文"
	default:
		return "English"
	}
}

var errorKeys = map[ErrorCode]string{
	CodeInvalid:      "err_invalid",
	CodeForward:      "err_forward",
	CodeUnauthorized: "err_unauthorized",
	CodeNotFound:     "err_not_found",
	CodeConflict:     "err_conflict",
	CodeCapacity:     "err_capacity",
	CodeTooLarge:     "err_too_large",
	CodeOffline:      "err_offline",
	CodeStorage:      "err_storage",
	CodeConfirm:      "err_confirm",
	CodeDeclined:     "err_declined",
	CodeArchiveHeld:  "err_held",
	CodeRefused:      "err_refused",
	CodeDownload:     "err_download",
	CodeRetryLimit:   "err_retry_limit",
	CodeCleanup:      "err_cleanup",
	CodeInternal:     "err_internal",
}

// Message localizes a stable failure reason.
func (c ErrorCode) Message(l Lang) string {
	key, ok := errorKeys[c]
	if !ok {
		key = "err_internal"
	}
	return text(l, key)
}

var stateNames = map[Lang]map[State]string{
	LangEN: {
		StateConfirm:       "Confirmation",
		StateQueued:        "Queued",
		StateResolving:     "Resolving",
		StateDownloading:   "Downloading",
		StateRetryWait:     "Waiting to retry",
		StatePaused:        "Paused",
		StateFailed:        "Failed",
		StateCancelled:     "Cancelled",
		StateStaged:        "Staged",
		StateWaitingVolume: "Waiting for volume",
		StateArchiving:     "Archiving",
		StateCompleted:     "Completed",
	},
	LangHans: {
		StateConfirm:       "待确认",
		StateQueued:        "排队中",
		StateResolving:     "解析中",
		StateDownloading:   "下载中",
		StateRetryWait:     "等待重试",
		StatePaused:        "已暂停",
		StateFailed:        "失败",
		StateCancelled:     "已取消",
		StateStaged:        "已暂存",
		StateWaitingVolume: "等待存储卷",
		StateArchiving:     "归档中",
		StateCompleted:     "已完成",
	},
	LangHant: {
		StateConfirm:       "待確認",
		StateQueued:        "排隊中",
		StateResolving:     "解析中",
		StateDownloading:   "下載中",
		StateRetryWait:     "等待重試",
		StatePaused:        "已暫停",
		StateFailed:        "失敗",
		StateCancelled:     "已取消",
		StateStaged:        "已暫存",
		StateWaitingVolume: "等待儲存卷",
		StateArchiving:     "歸檔中",
		StateCompleted:     "已完成",
	},
}

func stateLabel(l Lang, s State) string {
	if m, ok := stateNames[l]; ok {
		if v, ok := m[s]; ok {
			return v
		}
	}
	if v, ok := stateNames[LangEN][s]; ok {
		return v
	}
	return string(s)
}

// Waiting for an owner decision is not a storage failure.
func isArchiveWait(code ErrorCode) bool {
	return code == CodeConfirm || code == CodeDeclined || code == CodeArchiveHeld || code == CodeRefused
}

func taskStateLabel(l Lang, t Task) string {
	if t.State == StateWaitingVolume {
		switch t.Error {
		case CodeConfirm:
			return text(l, "wait_confirm")
		case CodeRefused:
			return text(l, "wait_refused")
		case CodeArchiveHeld:
			return text(l, "wait_held")
		case CodeDeclined:
			return text(l, "wait_declined")
		}
	}
	return stateLabel(l, t.State)
}

var messages = map[Lang]map[string]string{
	LangEN: {
		"help": `TeleVault · Send message links, one per line, up to 10. The owner can forward files directly.
/album MESSAGE_LINK
/history GROUP_OR_TOPIC_LINK FIRST_ID LAST_ID [mp4,jpg]
Dates may also be YYYY-MM-DD (UTC)
/tasks [STATE] list tasks; /task TASK_ID details
/pause /resume /cancel /retry /archive TASK_ID
/clean TASK_ID [TASK_ID...] remove staging for failed or cancelled tasks
/clean_all Preview and clear idle staging (owner only)
/refuse TASK_ID — keep this task staged and exclude it from Archive all (owner only).
/archive_all — request archiving for eligible staged tasks (owner only).
/queue /status /storage /flush /node /language`,

		"archive_batch_title":   "Archive to %s?",
		"archive_batch_size":    "%d files · %s total · %s free",
		"archive_preview_title": "Staged files for %s",
		"archive_preview_size":  "%d files · %s staged",
		"archive_preview_hint":  "Storage is not ready. Files are staged; confirmation will appear when it is ready.",
		"archive_batch_hint":    "Only the current file list will be approved. New files require another confirmation.",
		"archive_batch_confirm": "All files (%d)",
		"archive_batch_decline": "Not now",
		"archive_batch_page":    "Page %d of %d",
		"archive_all_done":      "Archive requested: %d tasks, %d files, %d targets. Confirmation is still required where configured.",
		"archive_all_empty":     "No staged tasks to archive.",
		"archive_page_updated":  "Archive list updated.",
		"archive_run_active":    "Archiving",
		"archive_run_cancel":    "Cancel archive batch",
		"archive_undo":          "Undo approval",
		"archive_undo_timer":    "Archiving starts in %d s",
		"archive_undo_done":     "Approval undone. Staged files retained.",
		"archive_run_cancelled": "Archive cancelled. %d files verified, %d stopped. Staging retained. Restore in Storage.",
		"archive_cancel_notice": "Cancellation requested; remaining files will not be archived.",
		"archive_run_ready":     "Approved · waiting to write",
		"archive_run_finishing": "Files verified · finalizing tasks",
		"archive_run_wait":      "Waiting for storage or confirmation",
		"archive_run_complete":  "All archive tasks completed",
		"archive_run_counts":    "Verified files: %d / %d · Tasks completed: %d / %d",
		"archive_run_bytes":     "Overall: %s / %s",
		"archive_run_current":   "Current file: %s",
		"archive_run_grouped":   "This task is included in the archive batch.",

		"err_invalid":      "Request failed. Check permissions, link, arguments, proxy, or storage. Send /help for usage.",
		"err_forward":      "Could not correlate this forwarded message. Forward the file alone or send the original link.",
		"err_unauthorized": "You are not allowed to do that.",
		"err_not_found":    "Task not found or not owned by you.",
		"err_conflict":     "Task state changed. Refresh and try again.",
		"err_capacity":     "Staging space is insufficient or over quota; the task will retry later.",
		"err_too_large":    "The file exceeds the configured size limit.",
		"err_offline":      "Proxy or Telegram is unavailable; the task will retry later.",
		"err_storage":      "Storage unavailable. Files are staged and waiting for archiving.",
		"err_confirm":      "Waiting for archive confirmation. Files are staged.",
		"err_declined":     "Archive declined for this mount; retry from the web UI.",
		"wait_confirm":     "Awaiting archive confirmation",
		"wait_declined":    "Archive deferred",
		"err_held":         "Batch cancelled. Staged files are retained until retry.",
		"wait_refused":     "Archive refused",
		"err_refused":      "Staged files retained. Archive all skips this task. Choose Archive now to include it again.",
		"wait_held":        "Batch cancelled",
		"err_download":     "Download failed; retrying automatically.",
		"err_retry_limit":  "Too many failed attempts. The task stopped. Retry or clean staging.",
		"err_cleanup":      "Failed to clean staging files.",
		"err_internal":     "Internal error. Try again later.",
		"eta":              "ETA",
		"error":            "Error",
		"source":           "Source",
		"attempts":         "Attempts",
		"files_count":      "Files: %d (archived %d, cleaned %d)",
		"file_archived":    "archived",
		"file_staged":      "staged",
		"file_cleaned":     "cleaned",
		"staging_cleaned":  "Staging files cleaned.",
		"created":          "Created",
		"updated":          "Updated",
		"topic":            "topic",
		"album":            "album",
		"forward":          "forward",
		"range":            "range",
		"cleaned_mark":     "cleaned",
		"queue_empty":      "No tasks.",
		"lang_current":     "Language: %s",
		"lang_usage":       "Usage: /language zh-hans | zh-hant | en",
		"lang_set":         "Language set to English.",
		"status":           "tdl %s · proxy=%t · %s\nstaging %s / %s",
		"storage_report":   "Storage:\n%s",
		"flush_done":       "Archive check triggered.",
		"node_switched":    "Node switched; route check failed, will retry automatically.",
		"node_verified":    "Node switched and route verified.",
		"ok_confirm":       "Task confirmed: %s",
		"ok_pause":         "Task paused: %s",
		"ok_resume":        "Task resumed: %s",
		"ok_cancel":        "Task cancelled: %s",
		"ok_retry":         "Task queued for retry: %s",
		"ok_refuse":        "Archive refused for %s. Staged files retained.",
		"ok_archive":       "Archive requested: %s",
		"ok_store_confirm": "Archive approved.",
		"ok_store_decline": "Archive postponed.",
		"prompt_closed":    "This archive request is no longer active.",
		"task_exists":      "Task already exists: %s",
		"ok_clean":         "Cleaned %d task(s), %d file(s), freed %s",
		"button_confirm":   "Confirm",
		"button_pause":     "Pause",
		"button_resume":    "Resume",
		"button_cancel":    "Cancel",
		"button_retry":     "Retry",
		"button_refuse":    "Refuse archive",
		"button_archive":   "Archive now",
		"button_clean":     "Clean staging",
		"clear_all":        "Clear all staging",
		"clear_preview":    "Permanently delete staged files for all users? %d tasks, %d files, %s. Skipped: %d. Includes waiting, refused and cancelled tasks. Active transfers, approved batches and archive destinations are protected. Expires in 2 min.",
		"clear_yes":        "Delete staged files",
		"clear_empty":      "Nothing to clear. Skipped: %d.",
		"clear_abort":      "Cleanup cancelled. No files deleted.",
		"clear_expired":    "Preview unavailable. Run /clean_all again.",
		"clear_skip":       " · Skipped or failed: %d",
	},
	LangHans: {
		"help": `TeleVault · 发送消息链接，每行一个，最多 10 条。主账号可直接转发文件。
/album 消息链接
/history 群组或话题链接 起始ID 结束ID [mp4,jpg]
日期也可用 YYYY-MM-DD（UTC）
/tasks [状态] 任务列表；/task 任务ID 详情
/pause /resume /cancel /retry /archive 任务ID
/clean 任务ID [任务ID...] 清理失败或取消任务的暂存文件
/clean_all 预览并清空全部空闲暂存文件（仅主人）
/refuse 任务ID 拒绝归档，保留暂存文件（仅主人）
/archive_all 全部归档，跳过已取消或拒绝的任务（仅主人）
/queue /status /storage /flush /node /language`,

		"archive_batch_title":   "归档到 %s？",
		"archive_batch_size":    "%d 个文件 · 共 %s · 可用 %s",
		"archive_preview_title": "等待存储就绪 · %s",
		"archive_preview_size":  "%d 个文件 · 共 %s 已暂存",
		"archive_preview_hint":  "存储暂不可用，文件已暂存；存储就绪后将在此消息中发起确认。",
		"archive_batch_hint":    "仅批准当前清单中的文件，新文件需要重新确认。",
		"archive_batch_confirm": "全部归档（%d）",
		"archive_batch_decline": "暂不归档",
		"archive_batch_page":    "第 %d / %d 页",
		"archive_all_done":      "已请求全部归档：%d 个任务、%d 个文件、%d 个目标。需要确认的挂载仍需批准。",
		"archive_all_empty":     "暂无待归档任务。",
		"archive_page_updated":  "归档清单已更新。",
		"archive_run_active":    "正在归档",
		"archive_run_cancel":    "取消本次归档",
		"archive_undo":          "撤销批准",
		"archive_undo_timer":    "将在 %d 秒后开始归档",
		"archive_undo_done":     "已撤销本次批准，暂存文件已保留。",
		"archive_run_cancelled": "本批次归档已取消。已验证 %d 个文件，停止 %d 个。暂存保留，可在存储页恢复。",
		"archive_cancel_notice": "已请求取消，剩余文件不会继续归档。",
		"archive_run_ready":     "已确认，等待写入",
		"archive_run_finishing": "文件已验证，正在完成任务",
		"archive_run_wait":      "等待存储或重新确认",
		"archive_run_complete":  "全部归档任务已完成",
		"archive_run_counts":    "已验证文件：%d / %d · 已完成任务：%d / %d",
		"archive_run_bytes":     "总体进度：%s / %s",
		"archive_run_current":   "当前文件：%s",
		"archive_run_grouped":   "此任务已合并至批量归档进度。",

		"err_invalid":      "无法执行。请检查权限、链接、参数、代理或存储状态。发送 /help 查看用法。",
		"err_forward":      "无法关联这条转发的消息。请单独转发文件，或直接发送原始链接。",
		"err_unauthorized": "没有权限执行此操作。",
		"err_not_found":    "找不到该任务，或任务不属于你。",
		"err_conflict":     "任务状态已变化，请刷新后重试。",
		"err_capacity":     "暂存空间不足或超出配额，任务将稍后重试。",
		"err_too_large":    "文件超过配置的大小上限。",
		"err_offline":      "代理或 Telegram 当前不可用，任务将稍后重试。",
		"err_storage":      "存储服务不可用，文件已暂存，等待归档。",
		"err_confirm":      "等待确认归档，文件已暂存。",
		"err_declined":     "本次挂载已暂缓归档，可在网页重试。",
		"wait_confirm":     "等待确认归档",
		"wait_declined":    "已暂缓归档",
		"err_held":         "本批次归档已取消，暂存文件保留，可单独重试。",
		"wait_refused":     "已拒绝归档",
		"err_refused":      "已保留暂存文件。「全部归档」会跳过此任务，点「立即归档」可恢复。",
		"wait_held":        "本批次已取消",
		"err_download":     "下载失败，将自动重试。",
		"err_retry_limit":  "下载失败次数过多，任务已停止。可重试或清理暂存。",
		"err_cleanup":      "清理暂存文件时出错。",
		"err_internal":     "内部错误，请稍后重试。",
		"eta":              "预计",
		"error":            "错误",
		"source":           "来源",
		"attempts":         "尝试次数",
		"files_count":      "文件：%d（已归档 %d，已清理 %d）",
		"file_archived":    "已归档",
		"file_staged":      "已暂存",
		"file_cleaned":     "已清理",
		"staging_cleaned":  "暂存文件已清理。",
		"created":          "创建",
		"updated":          "更新",
		"topic":            "话题",
		"album":            "相册",
		"forward":          "转发",
		"range":            "范围",
		"cleaned_mark":     "已清理",
		"queue_empty":      "没有任务。",
		"lang_current":     "当前语言：%s",
		"lang_usage":       "用法：/language zh-hans | zh-hant | en",
		"lang_set":         "语言已切换为简体中文。",
		"status":           "tdl %s · 代理=%t · %s\n暂存 %s / %s",
		"storage_report":   "存储服务：\n%s",
		"flush_done":       "已触发归档检查。",
		"node_switched":    "节点已切换，但路由检查失败，将自动重试。",
		"node_verified":    "节点已切换并验证通过。",
		"ok_confirm":       "已确认任务 %s",
		"ok_pause":         "已暂停任务 %s",
		"ok_resume":        "已继续任务 %s",
		"ok_cancel":        "已取消任务 %s",
		"ok_retry":         "已重新排队任务 %s",
		"ok_refuse":        "已拒绝归档 %s，暂存文件保留。",
		"ok_archive":       "已触发归档 %s",
		"ok_store_confirm": "已确认归档。",
		"ok_store_decline": "已暂缓归档。",
		"prompt_closed":    "此归档请求已结束。",
		"task_exists":      "任务已存在：%s",
		"ok_clean":         "已清理 %d 个任务、%d 个文件，释放 %s",
		"button_confirm":   "确认范围",
		"button_pause":     "暂停",
		"button_resume":    "继续",
		"button_cancel":    "取消",
		"button_retry":     "重试",
		"button_refuse":    "拒绝归档",
		"button_archive":   "立即归档",
		"button_clean":     "清理暂存",
		"clear_all":        "清空全部暂存",
		"clear_preview":    "确认永久删除所有用户的暂存文件？共 %d 个任务、%d 个文件，合计 %s，跳过 %d 个任务。包含待确认、已拒绝和已取消的任务。正在传输、已批准的批次和归档目标不受影响。两分钟内有效。",
		"clear_yes":        "确认删除暂存文件",
		"clear_empty":      "没有可清理的文件，跳过 %d 个任务。",
		"clear_abort":      "已取消清理，未删除文件。",
		"clear_expired":    "预览已失效，请重新发送 /clean_all。",
		"clear_skip":       " · 跳过或失败 %d 个任务",
	},
	LangHant: {
		"help": `TeleVault · 傳送訊息連結，每行一個，最多 10 條。主帳號可直接轉送檔案。
/album 訊息連結
/history 群組或話題連結 起始ID 結束ID [mp4,jpg]
日期也可用 YYYY-MM-DD（UTC）
/tasks [狀態] 任務列表；/task 任務ID 詳情
/pause /resume /cancel /retry /archive 任務ID
/clean 任務ID [任務ID...] 清理失敗或取消任務的暫存檔案
/clean_all 預覽並清空全部閒置暫存檔案（僅擁有者）
/refuse 任務ID 拒絕歸檔，保留暫存檔案（僅擁有者）
/archive_all 全部歸檔，跳過已取消或拒絕的任務（僅擁有者）
/queue /status /storage /flush /node /language`,

		"archive_batch_title":   "歸檔到 %s？",
		"archive_batch_size":    "%d 個檔案 · 共 %s · 可用 %s",
		"archive_preview_title": "等待儲存就緒 · %s",
		"archive_preview_size":  "%d 個檔案 · 共 %s 已暫存",
		"archive_preview_hint":  "儲存暫時無法使用，檔案已暫存；儲存就緒後將在此訊息中發起確認。",
		"archive_batch_hint":    "僅批准目前清單中的檔案，新檔案需要重新確認。",
		"archive_batch_confirm": "全部歸檔（%d）",
		"archive_batch_decline": "暫不歸檔",
		"archive_batch_page":    "第 %d / %d 頁",
		"archive_all_done":      "已請求全部歸檔：%d 個任務、%d 個檔案、%d 個目標。需要確認的掛載仍需批准。",
		"archive_all_empty":     "暫無待歸檔任務。",
		"archive_page_updated":  "歸檔清單已更新。",
		"archive_run_active":    "正在歸檔",
		"archive_run_cancel":    "取消本次歸檔",
		"archive_undo":          "撤銷批准",
		"archive_undo_timer":    "將在 %d 秒後開始歸檔",
		"archive_undo_done":     "已撤銷本次批准，暫存檔案已保留。",
		"archive_run_cancelled": "本批次歸檔已取消。已驗證 %d 個檔案，停止 %d 個。暫存保留，可在儲存頁恢復。",
		"archive_cancel_notice": "已請求取消，剩餘檔案不會繼續歸檔。",
		"archive_run_ready":     "已確認，等待寫入",
		"archive_run_finishing": "檔案已驗證，正在完成任務",
		"archive_run_wait":      "等待儲存或重新確認",
		"archive_run_complete":  "全部歸檔任務已完成",
		"archive_run_counts":    "已驗證檔案：%d / %d · 已完成任務：%d / %d",
		"archive_run_bytes":     "總體進度：%s / %s",
		"archive_run_current":   "目前檔案：%s",
		"archive_run_grouped":   "此任務已合併至批次歸檔進度。",

		"err_invalid":      "無法執行。請檢查權限、連結、參數、代理或儲存狀態。傳送 /help 查看用法。",
		"err_forward":      "無法關聯這則轉送的訊息。請單獨轉送檔案，或直接傳送原始連結。",
		"err_unauthorized": "沒有權限執行此操作。",
		"err_not_found":    "找不到該任務，或任務不屬於你。",
		"err_conflict":     "任務狀態已變更，請重新整理後再試。",
		"err_capacity":     "暫存空間不足或超出配額，任務將稍後重試。",
		"err_too_large":    "檔案超過設定的大小上限。",
		"err_offline":      "代理或 Telegram 目前無法使用，任務將稍後重試。",
		"err_storage":      "儲存服務無法使用，檔案已暫存，等待歸檔。",
		"err_confirm":      "等待確認歸檔，檔案已暫存。",
		"err_declined":     "本次掛載已暫緩歸檔，可在網頁重試。",
		"wait_confirm":     "等待確認歸檔",
		"wait_declined":    "已暫緩歸檔",
		"err_held":         "本批次歸檔已取消，暫存檔案保留，可單獨重試。",
		"wait_refused":     "已拒絕歸檔",
		"err_refused":      "已保留暫存檔案。「全部歸檔」會跳過此任務，點「立即歸檔」可恢復。",
		"wait_held":        "本批次已取消",
		"err_download":     "下載失敗，將自動重試。",
		"err_retry_limit":  "下載失敗次數過多，任務已停止。可重試或清理暫存。",
		"err_cleanup":      "清理暫存檔案時發生錯誤。",
		"err_internal":     "內部錯誤，請稍後再試。",
		"eta":              "預計",
		"error":            "錯誤",
		"source":           "來源",
		"attempts":         "嘗試次數",
		"files_count":      "檔案：%d（已歸檔 %d，已清理 %d）",
		"file_archived":    "已歸檔",
		"file_staged":      "已暫存",
		"file_cleaned":     "已清理",
		"staging_cleaned":  "暫存檔案已清理。",
		"created":          "建立",
		"updated":          "更新",
		"topic":            "話題",
		"album":            "相簿",
		"forward":          "轉送",
		"range":            "範圍",
		"cleaned_mark":     "已清理",
		"queue_empty":      "沒有任務。",
		"lang_current":     "目前語言：%s",
		"lang_usage":       "用法：/language zh-hans | zh-hant | en",
		"lang_set":         "語言已切換為繁體中文。",
		"status":           "tdl %s · 代理=%t · %s\n暫存 %s / %s",
		"storage_report":   "儲存服務：\n%s",
		"flush_done":       "已觸發歸檔檢查。",
		"node_switched":    "節點已切換，但路由檢查失敗，將自動重試。",
		"node_verified":    "節點已切換並驗證通過。",
		"ok_confirm":       "已確認任務 %s",
		"ok_pause":         "已暫停任務 %s",
		"ok_resume":        "已繼續任務 %s",
		"ok_cancel":        "已取消任務 %s",
		"ok_retry":         "已重新排隊任務 %s",
		"ok_refuse":        "已拒絕歸檔 %s，暫存檔案保留。",
		"ok_archive":       "已觸發歸檔 %s",
		"ok_store_confirm": "已確認歸檔。",
		"ok_store_decline": "已暫緩歸檔。",
		"prompt_closed":    "此歸檔請求已結束。",
		"task_exists":      "任務已存在：%s",
		"ok_clean":         "已清理 %d 個任務、%d 個檔案，釋放 %s",
		"button_confirm":   "確認範圍",
		"button_pause":     "暫停",
		"button_resume":    "繼續",
		"button_cancel":    "取消",
		"button_retry":     "重試",
		"button_refuse":    "拒絕歸檔",
		"button_archive":   "立即歸檔",
		"button_clean":     "清理暫存",
		"clear_all":        "清空全部暫存",
		"clear_preview":    "確認永久刪除所有使用者的暫存檔案？共 %d 個任務、%d 個檔案，合計 %s，跳過 %d 個任務。包含待確認、已拒絕和已取消的任務。正在傳輸、已批准的批次和歸檔目標不受影響。兩分鐘內有效。",
		"clear_yes":        "確認刪除暫存檔案",
		"clear_empty":      "沒有可清理的檔案，跳過 %d 個任務。",
		"clear_abort":      "已取消清理，未刪除檔案。",
		"clear_expired":    "預覽已失效，請重新傳送 /clean_all。",
		"clear_skip":       " · 跳過或失敗 %d 個任務",
	},
}

func text(l Lang, key string, args ...any) string {
	m, ok := messages[l]
	if !ok {
		m = messages[LangEN]
	}
	s, ok := m[key]
	if !ok || s == "" {
		s = messages[LangEN][key]
	}
	if len(args) == 0 {
		return s
	}
	return fmt.Sprintf(s, args...)
}

func sourceText(s Source, l Lang) string {
	if s.Peer == "" {
		return ""
	}
	if s.Forward != nil {
		return s.Peer + " · " + text(l, "forward")
	}
	parts := []string{s.Peer}
	if s.Topic > 0 {
		parts = append(parts, fmt.Sprintf("%s %d", text(l, "topic"), s.Topic))
	}
	if s.Album {
		parts = append(parts, text(l, "album"))
	}
	if s.Mode == "time" {
		a := time.Unix(int64(s.First), 0).UTC().Format(time.DateOnly)
		b := time.Unix(int64(s.Last), 0).UTC().Format(time.DateOnly)
		parts = append(parts, fmt.Sprintf("%s %s–%s", text(l, "range"), a, b))
	} else if s.First > 0 {
		parts = append(parts, fmt.Sprintf("%s %d–%d", text(l, "range"), s.First, s.Last))
	}
	if s.Extensions != "" {
		parts = append(parts, s.Extensions)
	}
	return strings.Join(parts, " · ")
}

func brief(t Task, l Lang) string {
	var b strings.Builder
	b.WriteString(t.ID)
	b.WriteString(" ")
	b.WriteString(taskStateLabel(l, t))
	if t.Percent >= 0 {
		fmt.Fprintf(&b, " %.1f%%", t.Percent)
	}
	if t.Total > 0 {
		fmt.Fprintf(&b, " %s/%s", formatBytes(t.Bytes), formatBytes(t.Total))
	} else if t.Bytes > 0 {
		fmt.Fprintf(&b, " %s", formatBytes(t.Bytes))
	}
	if t.Error != "" {
		fmt.Fprintf(&b, " · %s", t.Error.Message(l))
	}
	if t.Cleaned && (t.State == StateFailed || t.State == StateCancelled) {
		b.WriteString(" · " + text(l, "cleaned_mark"))
	}
	return b.String()
}

func describe(t Task, l Lang, detail bool) string {
	var b strings.Builder
	b.WriteString(t.ID)
	b.WriteByte('\n')
	b.WriteString(taskStateLabel(l, t))
	if t.Percent >= 0 {
		fmt.Fprintf(&b, " · %.1f%%", t.Percent)
	}
	if t.Total > 0 {
		fmt.Fprintf(&b, " · %s / %s", formatBytes(t.Bytes), formatBytes(t.Total))
	} else if t.Bytes > 0 {
		fmt.Fprintf(&b, " · %s", formatBytes(t.Bytes))
	}
	if t.Speed > 0 {
		fmt.Fprintf(&b, " · %s/s", formatBytes(t.Speed))
		if t.ETA > 0 {
			fmt.Fprintf(&b, " · %s %s", text(l, "eta"), formatDuration(t.ETA))
		}
	}
	if isArchiveWait(t.Error) {
		fmt.Fprintf(&b, "\n%s", t.Error.Message(l))
	} else if t.Error != "" {
		fmt.Fprintf(&b, "\n%s: %s", text(l, "error"), t.Error.Message(l))
	}
	if t.State == StateConfirm || detail {
		if src := sourceText(t.Source, l); src != "" {
			fmt.Fprintf(&b, "\n%s: %s", text(l, "source"), src)
		}
	}
	if detail {
		if t.Attempts > 0 {
			fmt.Fprintf(&b, "\n%s: %d", text(l, "attempts"), t.Attempts)
		}
		fmt.Fprintf(&b, "\n%s", text(l, "files_count", t.FileCount, t.ArchivedCount, t.CleanedCount))
		if t.Cleaned {
			b.WriteString("\n" + text(l, "staging_cleaned"))
		}
		if t.Created > 0 {
			fmt.Fprintf(&b, "\n%s: %s", text(l, "created"), formatTime(t.Created))
		}
		if t.Updated > 0 {
			fmt.Fprintf(&b, "\n%s: %s", text(l, "updated"), formatTime(t.Updated))
		}
	} else if t.Cleaned && (t.State == StateFailed || t.State == StateCancelled) {
		b.WriteString("\n" + text(l, "staging_cleaned"))
	}
	return b.String()
}
