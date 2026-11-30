package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const streamCommentsTable = "concierge.stream_comments"

type streamCapture struct {
	ID          string    `json:"id"`
	RawText     string    `json:"raw_text"`
	Title       string    `json:"title"`
	Category    string    `json:"category"`
	TargetTable string    `json:"target_table"`
	CreatedAt   time.Time `json:"created_at"`
}

type streamComment struct {
	InboxItemID string `json:"inbox_item_id"`
	AuthorName  string `json:"author_name"`
	Body        string `json:"body"`
}

type streamTask struct {
	task
	CreatedAt   time.Time `json:"created_at"`
	CompletedAt time.Time `json:"completed_at"`
}

type streamActivity struct {
	ID        json.RawMessage `json:"id"`
	TargetID  string          `json:"target_id"`
	Action    string          `json:"action"`
	OldData   streamTask      `json:"old_data"`
	NewData   streamTask      `json:"new_data"`
	CreatedAt time.Time       `json:"created_at"`
}

type streamItem struct {
	key, inboxID, category, text string
	at                           time.Time
	comments                     []streamComment
}

type streamDay struct {
	date  string
	items []streamItem
}

type streamLoaded struct {
	days       []streamDay
	commentErr error
	taskErr    error
	err        error
}

func groupStream(items []streamItem, local *time.Location) []streamDay {
	byDate := make(map[string][]streamItem)
	for _, item := range items {
		date := item.at.In(local).Format(time.DateOnly)
		byDate[date] = append(byDate[date], item)
	}
	days := make([]streamDay, 0, len(byDate))
	for date, entries := range byDate {
		slices.SortStableFunc(entries, func(a, b streamItem) int {
			return cmp.Or(a.at.Compare(b.at), strings.Compare(a.key, b.key))
		})
		days = append(days, streamDay{date, entries})
	}
	slices.SortFunc(days, func(a, b streamDay) int { return strings.Compare(b.date, a.date) })
	return days
}

func captureCategory(category, table string) string {
	for _, value := range []string{category, table} {
		switch strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), "core.") {
		case "task", "tasks":
			return "Task"
		case "completed":
			return "Completed"
		case "entry", "entries":
			return "Entry"
		case "note", "notes":
			return "Note"
		case "place", "places":
			return "Place"
		case "library", "library_items":
			return "Library"
		case "question", "questions":
			return "Question"
		}
	}
	return "Uncategorized"
}

func missingStreamDeletedAt(err error, table string) bool {
	var problem *apiError
	return errors.As(err, &problem) && problem.status == http.StatusBadRequest &&
		strings.Contains(problem.message, table+".deleted_at does not exist")
}

func (c *client) loadStream(local *time.Location) streamLoaded {
	var captures []streamCapture
	query := url.Values{
		"deleted_at": {"is.null"}, "order": {"created_at.desc,id.desc"}, "limit": {"200"},
	}
	_, err := c.rest(http.MethodGet, "concierge.inbox_items", query, "", nil, &captures)
	if missingStreamDeletedAt(err, "inbox_items") {
		query.Del("deleted_at")
		_, err = c.rest(http.MethodGet, "concierge.inbox_items", query, "", nil, &captures)
	}
	if err != nil {
		return streamLoaded{err: fmt.Errorf("load inbox: %w", err)}
	}

	var result streamLoaded
	commentsByItem := make(map[string][]streamComment)
	softDelete := true
	for batch := range slices.Chunk(captures, 50) {
		ids := make([]string, len(batch))
		for i, capture := range batch {
			ids[i] = capture.ID
		}
		const columns, order = "inbox_item_id,author_name,body", "created_at.asc,id.asc"
		filter := url.Values{"inbox_item_id": {"in.(" + strings.Join(ids, ",") + ")"}}
		comments, err := listRowsWithSoftDelete[streamComment](c, streamCommentsTable, columns, order, filter, softDelete)
		if softDelete && missingStreamDeletedAt(err, "stream_comments") {
			softDelete = false
			comments, err = listRowsWithSoftDelete[streamComment](c, streamCommentsTable, columns, order, filter, softDelete)
		}
		if err != nil {
			result.commentErr = err
			break
		}
		for _, comment := range comments {
			commentsByItem[comment.InboxItemID] = append(commentsByItem[comment.InboxItemID], comment)
		}
	}

	items := make([]streamItem, 0, len(captures))
	for _, capture := range captures {
		items = append(items, streamItem{
			key: "inbox:" + capture.ID, inboxID: capture.ID, at: capture.CreatedAt,
			category: captureCategory(capture.Category, capture.TargetTable),
			text:     cmp.Or(capture.RawText, capture.Title, "(empty capture)"), comments: commentsByItem[capture.ID],
		})
	}
	taskItems, err := c.streamTasks()
	result.taskErr = err
	result.days = groupStream(append(items, taskItems...), local)
	return result
}

func (c *client) streamTasks() ([]streamItem, error) {
	var activity []streamActivity
	_, activityErr := c.rest(http.MethodGet, "concierge.agent_activity", url.Values{
		"target_table": {"eq.core.tasks"}, "order": {"created_at.desc,id.desc"}, "limit": {"100"},
	}, "", nil, &activity)
	tasks, err := listRows[streamTask](c, "core.tasks", "*", "created_at.desc,id.desc", nil)

	titles := make(map[string]string)
	for _, t := range tasks {
		titles[t.ID] = t.Title
	}
	var items []streamItem
	created := make(map[string]bool)
	completed := make(map[string]bool)
	for _, a := range activity {
		id := cmp.Or(a.TargetID, a.NewData.ID)
		title := cmp.Or(a.NewData.Title, titles[id], a.OldData.Title)
		if title == "" || a.CreatedAt.IsZero() {
			continue
		}
		action := strings.ToLower(a.Action)
		key := "activity:" + cmp.Or(string(a.ID), id+":"+a.CreatedAt.Format(time.RFC3339Nano))
		if action == "insert" || action == "create" || action == "created" {
			created[id] = true
			items = append(items, streamItem{key: key + ":created", category: "Task", text: title, at: a.CreatedAt})
		}
		if action == "complete" || action == "completed" ||
			(a.NewData.Status == "done" && a.OldData.Status != "" && a.OldData.Status != "done") {
			completed[id] = true
			items = append(items, streamItem{key: key + ":done", category: "Completed", text: title, at: a.CreatedAt})
		}
	}
	for _, t := range tasks {
		if !created[t.ID] && !t.CreatedAt.IsZero() {
			items = append(items, streamItem{key: "task:" + t.ID, category: "Task", text: t.Title, at: t.CreatedAt})
		}
		at := cmp.Or(t.CompletedAt, t.UpdatedAt)
		if t.Status == "done" && !completed[t.ID] && !at.IsZero() {
			items = append(items, streamItem{key: "done:" + t.ID, category: "Completed", text: t.Title, at: at})
		}
	}
	if err != nil && activityErr != nil {
		return items, err
	}
	return items, nil
}
