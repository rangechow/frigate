package frigate

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

func (s *Server) scheduleTime() time.Time {
	if s.scheduleNow != nil {
		return s.scheduleNow().UTC()
	}
	return now()
}

func scheduleDisplayName(st *State, key string) string {
	if who, ok := st.Access.Accounts[key]; ok {
		return who.Name
	}
	if strings.HasPrefix(key, "open:") {
		return "共享管理员"
	}
	if st.Access.Mode != "" && strings.HasPrefix(key, "gateway:") {
		return "历史操作者"
	}
	return key
}
func projectScheduleRecord(st *State, r ScheduleRecord, manager bool) ScheduleRecord {
	if !manager {
		r.Snapshot = nil
		r.Actor = ""
		r.ActorName = ""
	} else if st.Access.Mode != "" {
		if r.ActorName != "" {
			r.Actor = r.ActorName
		} else {
			r.Actor = scheduleDisplayName(st, r.Actor)
		}
		if r.Snapshot != nil {
			snapshot := *r.Snapshot
			snapshot.CreatedBy = scheduleDisplayName(st, snapshot.CreatedBy)
			snapshot.UpdatedBy = scheduleDisplayName(st, snapshot.UpdatedBy)
			r.Snapshot = &snapshot
		}
	}
	if w, ok := st.Works[r.WorkID]; ok {
		r.WorkStatus = w.Status
		r.Identifier = w.Identifier
	}
	if run, ok := st.Runs[r.RunID]; ok {
		r.RunStatus = run.Status
		if run.Observation == "unknown" {
			r.RunStatus = "unknown"
		}
		if run.Reason == "follow_up_invalidated" {
			r.RunReason = run.Error
		}
		r.Started = run.Started
	}
	return r
}

func projectSchedule(st *State, s WorkSchedule, detail, manager bool) WorkSchedule {
	s.CodexGrant = nil
	if !detail || !manager && st.Principal.Scope != "viewer" {
		s.Template = nil
		s.Instruction = ""
		s.Target = nil
	}
	if st.Access.Mode != "" {
		s.CreatedBy = scheduleDisplayName(st, s.CreatedBy)
		s.UpdatedBy = scheduleDisplayName(st, s.UpdatedBy)
	} else if !manager {
		s.CreatedBy = ""
		s.UpdatedBy = ""
	}
	if s.Last != nil {
		recent := projectScheduleRecord(st, *s.Last, manager)
		s.Last = &recent
	}
	return s
}

func (s *Server) scheduleHistory(w http.ResponseWriter, r *http.Request, path []string, p Principal) {
	q := r.URL.Query()
	kind := "occurrence"
	if path[2] == "changes" {
		kind = "change"
	}
	manager := s.automationManager(p)
	records, err := s.Store.ScheduleHistory(r.Context(), path[1], kind, q.Get("outcome"), q.Get("occurrence_id"), q.Get("cursor"), queryLimit(q))
	if err == nil {
		err = s.Store.View(r.Context(), func(st *State) error {
			if _, ok := st.Schedules[path[1]]; !ok {
				return missing()
			}
			for i, row := range records.Items {
				records.Items[i] = projectScheduleRecord(st, row, manager || p.Scope == "viewer")
			}
			return nil
		})
	}
	if err != nil {
		errorReply(w, err)
		return
	}
	s.businessReply(w, p, 200, records)
}

func scheduleList(st *State, q url.Values, manager bool, at time.Time) any {
	rows := []WorkSchedule{}
	state := q.Get("state")
	associated := map[string]bool{}
	if q.Get("q") != "" {
		for _, w := range st.Works {
			if w.Schedule != nil && match(q.Get("q"), w.Identifier) {
				associated[w.Schedule.ScheduleID] = true
			}
		}
	}
	for _, s := range st.Schedules {
		if state != "" && state != s.Status && !(state == "live" && !among(s.Status, "finished", "archived")) ||
			q.Get("action") != "" && q.Get("action") != s.Action ||
			q.Get("kind") != "" && q.Get("kind") != s.Rule.Kind ||
			q.Get("work_id") != "" && q.Get("work_id") != s.WorkID ||
			q.Get("assignee_id") != "" && q.Get("assignee_id") != s.AssigneeID ||
			!associated[s.ID] && !match(q.Get("q"), s.Name, st.Works[s.WorkID].Identifier) {
			continue
		}
		rows = append(rows, projectSchedule(st, s, false, manager))
	}
	slices.SortFunc(rows, func(a, b WorkSchedule) int {
		rank := func(s WorkSchedule) int {
			switch s.Status {
			case "needs_attention":
				return 0
			case "active":
				return 1
			case "paused":
				return 2
			}
			return 3
		}
		if diff := rank(a) - rank(b); diff != 0 {
			return diff
		}
		if a.Next != nil && b.Next != nil && !a.Next.Equal(*b.Next) {
			return a.Next.Compare(*b.Next)
		}
		if c := b.Updated.Compare(a.Updated); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	res := page(rows, q, func(v WorkSchedule) string { return v.ID })
	res["can_manage"], res["enabled"], res["control_revision"] = manager, !st.ScheduleDisabled, st.ScheduleControlRevision
	res["metrics"] = collectScheduleMetrics(st, at)
	return res
}

func scheduleDetail(st *State, s WorkSchedule, manager bool) map[string]any {
	res := map[string]any{"can_manage": manager, "enabled": !st.ScheduleDisabled, "schedule": projectSchedule(st, s, true, manager)}
	if w, ok := st.Works[s.WorkID]; ok {
		res["work"] = scheduleWorkSummary(w)
	}
	if !among(s.Status, "archived", "finished") {
		b := indexSchedules(st).blocks(st, s)
		if len(b.Works) > 0 {
			res["blockers"] = b.Works
		}
		if len(b.Runs) > 0 {
			res["blocking_runs"] = b.Runs
		}
	}
	return res
}

func scheduleDecode(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return scheduleInputError(err)
	}
	// PostgreSQL jsonb rejects NULs, including escaped NULs nested in inputs.
	if b, _ := json.Marshal(dst); bytes.Contains(b, []byte(`\u0000`)) {
		return invalid("invalid_schedule", "定时任务不能含有空字符")
	}
	return nil
}

func (s *Server) scheduleAPI(st *State, method string, path []string, query url.Values, raw json.RawMessage) (any, error) {
	at := s.scheduleTime()
	manager := s.automationManager(st.Principal)
	sid := pathPart(path, 1)
	if method == "GET" {
		if len(path) == 1 {
			return scheduleList(st, query, manager, at), nil
		}
		if item, ok := st.Schedules[sid]; ok && len(path) == 2 {
			return scheduleDetail(st, item, manager), nil
		}
		return nil, missing()
	}
	if !manager {
		return nil, forbidden()
	}
	if method == "POST" && len(path) == 2 && sid == "control" {
		return controlSchedules(st, raw, at)
	}
	var q scheduleRequest
	dry := method == "POST" && len(path) == 2 && sid == "preview-trigger"
	switch {
	case dry, method == "POST" && len(path) == 1, method == "PUT" && len(path) == 2:
		if err := scheduleDecode(raw, &q); err != nil {
			return nil, err
		}
		if dry {
			if q.Operation == "" {
				q.Operation = "create"
			}
			if !among(q.Operation, "create", "update", "resume", "run-now") {
				return nil, invalid("invalid_operation", "预览操作无效")
			}
		} else {
			op := "create"
			if method == "PUT" {
				op = "update"
			}
			if q.Operation != "" && q.Operation != op || q.ID != "" && q.ID != sid {
				return nil, invalid("invalid_schedule", "操作或计划编号不一致")
			}
			q.ID, q.Operation = sid, op
		}
	case method == "POST" && len(path) == 3 && among(path[2], "pause", "resume", "archive", "run-now"):
		var a struct {
			Revision int    `json:"expected_revision"`
			Preview  string `json:"preview_revision"`
		}
		if err := scheduleDecode(raw, &a); err != nil {
			return nil, err
		}
		q.ID, q.Operation, q.Revision, q.Preview = sid, path[2], a.Revision, a.Preview
	default:
		return nil, missing()
	}
	var original WorkSchedule
	if q.Operation != "create" {
		var ok bool
		original, ok = st.Schedules[q.ID]
		if !ok {
			return nil, missing()
		}
		if err := revision(original.Revision, q.Revision); err != nil {
			return nil, err
		}
	}
	switch q.Operation {
	case "pause", "archive":
		if q.Operation == "pause" {
			if original.Status != "active" {
				return nil, conflict("not_active", "计划未启用")
			}
			transitionSchedule(st, original, "paused", "已手动暂停", at)
		} else {
			if original.Status == "archived" {
				return nil, conflict("schedule_archived", "计划已归档")
			}
			transitionSchedule(st, original, "archived", "已归档", at)
		}
		return scheduleDetail(st, st.Schedules[q.ID], true), nil
	}
	proof, err := previewSchedule(st, q, original, at)
	if err != nil {
		if !dry && q.Preview != "" {
			if p, ok := err.(*problem); ok && p.Code == "no_future_occurrence" {
				return nil, conflict("preview_changed", "首期时间已过，请重新预览")
			}
		}
		return nil, err
	}
	if dry {
		return proof, nil
	}
	if q.Preview == "" || q.Preview != proof.Revision {
		return nil, conflict("preview_changed", "时间、工作或派发目标已变化，请重新预览")
	}
	item := proof.schedule
	if q.Operation == "run-now" {
		if proof.reason() != "" {
			return nil, conflict("schedule_blocked", proof.reason())
		}
		idx := indexSchedules(st)
		if idx.queued >= scheduleQueueLimit {
			return nil, &problem{Status: 429, Code: "schedule_queue_full", Message: "定时队列已满，请稍后重试"}
		}
		record := scheduleOccurrence(item, at, at)
		record.Mode, record.Actor, record.ActorName = "manual", scheduleActor(st), actorName(st)
		if err := fireSchedule(st, idx, &item, proof.calendar, &record); err != nil {
			return nil, err
		}
		recordOccurrence(st, &item, record)
		res := scheduleDetail(st, item, true)
		res["occurrence"] = item.Last
		return res, nil
	}
	if item.ID == "" {
		item.ID, item.Created, item.CreatedBy = id(), at, scheduleActor(st)
	}
	if proof.initial != nil {
		result, err := workWrite(st, "", *proof.initial, nil, false)
		if err != nil {
			return nil, err
		}
		w := result.(map[string]any)["entity"].(Work)
		item.WorkID = w.ID
		activity(st, w.ID, "", "", "follow_up_scheduled", "创建时已预约 · "+item.Name)
	}
	item.Reason = ""
	action := map[string]string{"create": "创建", "update": "编辑", "resume": "恢复"}[q.Operation]
	saveSchedule(st, item, action, at)
	return scheduleDetail(st, st.Schedules[item.ID], true), nil
}

func controlSchedules(st *State, raw json.RawMessage, at time.Time) (any, error) {
	var control struct {
		Enabled  *bool `json:"enabled"`
		Revision *int  `json:"expected_revision"`
	}
	if err := scheduleDecode(raw, &control); err != nil {
		return nil, err
	}
	if control.Enabled == nil || control.Revision == nil {
		return nil, invalid("invalid_control", "请输入启用状态与当前修订")
	}
	if err := revision(st.ScheduleControlRevision, *control.Revision); err != nil {
		return nil, err
	}
	enabled := *control.Enabled
	if enabled == st.ScheduleDisabled {
		st.ScheduleDisabled = !enabled
		st.ScheduleControlRevision++
		for _, item := range st.Schedules {
			if item.Status != "active" {
				continue
			}
			if !enabled {
				saveSchedule(st, item, "全局停用", at)
				continue
			}
			cal, err := parseScheduleRule(item.Rule)
			if err != nil {
				transitionSchedule(st, item, "needs_attention", err.Error(), at)
				continue
			}
			next := cal.next(item.after(at))
			if next.IsZero() {
				if item.Rule.Kind == "once" {
					transitionSchedule(st, item, "needs_attention", "全局停用期间已过期，请改期", at)
				} else {
					transitionSchedule(st, item, "finished", "全局停用期间已到截止日期", at)
				}
				continue
			}
			item.Next, item.Reason = &next, ""
			saveSchedule(st, item, "全局恢复", at)
		}
	}
	return map[string]any{"can_manage": true, "enabled": enabled, "control_revision": st.ScheduleControlRevision}, nil
}
