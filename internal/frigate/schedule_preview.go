package frigate

import (
	"strings"
	"time"
)

type scheduleRequest struct {
	Operation    string            `json:"operation"`
	ID           string            `json:"schedule_id"`
	Revision     int               `json:"expected_revision"`
	Preview      string            `json:"preview_revision"`
	Name         string            `json:"name"`
	Action       string            `json:"action"`
	Status       string            `json:"state"`
	Rule         ScheduleRule      `json:"rule"`
	Overlap      string            `json:"overlap"`
	Template     *ScheduleTemplate `json:"template"`
	WorkID       string            `json:"work_id"`
	WorkRevision int               `json:"expected_work_revision"`
	Instruction  string            `json:"instruction"`
	Initial      *ScheduleTemplate `json:"initial_work"`
}

type schedulePreview struct {
	scheduleBlocks
	CodexSubscription bool        `json:"codex_subscription_required,omitempty"`
	Now               time.Time   `json:"now"`
	Times             []time.Time `json:"times"`
	WeekCount         int         `json:"week_count"`
	Targets           []Target    `json:"targets"`
	First             *Work       `json:"first_work,omitempty"`
	Instruction       string      `json:"instruction,omitempty"`
	Warnings          []string    `json:"warnings"`
	Revision          string      `json:"preview_revision"`
	schedule          WorkSchedule
	calendar          *scheduleCalendar
	initial           *WorkWrite
}

func scheduleDraft(q scheduleRequest, original WorkSchedule) (WorkSchedule, error) {
	item := original
	switch q.Operation {
	case "resume", "run-now":
		if q.Operation == "resume" {
			if !among(item.Status, "paused", "needs_attention") {
				return item, conflict("cannot_resume", "只有暂停或需处理的计划可恢复")
			}
			item.Status = "active"
		} else if item.Status != "active" || item.Rule.Kind != "cron" || item.Action != "create_work" {
			return item, conflict("cannot_run_now", "仅启用中的周期新建计划可额外派发")
		}
		return item, nil
	case "create":
		if q.ID != "" || q.Revision != 0 {
			return item, invalid("invalid_schedule", "新建计划不能指定 ID 或修订号")
		}
	case "update":
		if among(item.Status, "finished", "archived") || item.Action != q.Action || item.WorkID != q.WorkID || q.Initial != nil {
			return item, conflict("immutable_schedule", "已结束计划、计划类型和跟进目标不可改写")
		}
	default:
		return item, invalid("invalid_operation", "计划操作无效")
	}
	item.Name = norm(q.Name)
	if item.Name == "" || len(item.Name) > 200 {
		return item, invalid("invalid_schedule_name", "请填写计划名称，限 200 字节")
	}
	item.Action, item.Status, item.Rule, item.Overlap = q.Action, q.Status, q.Rule, q.Overlap
	if item.Status == "" {
		item.Status = "active"
	}
	if item.Status == "needs_attention" && original.Status == "needs_attention" {
		item.Status = "paused"
	}
	if !among(item.Status, "active", "paused") {
		return item, invalid("invalid_schedule_state", "只能保存为启用或暂停")
	}
	item.Template, item.WorkID, item.Instruction = q.Template, q.WorkID, norm(q.Instruction)
	switch item.Action {
	case "create_work":
		if item.Template == nil || item.WorkID != "" || q.Initial != nil || item.Instruction != "" || q.WorkRevision != 0 {
			return item, invalid("invalid_schedule", "新建计划只能使用工作模板")
		}
		if item.Rule.Kind == "cron" {
			if item.Overlap == "" {
				item.Overlap = "skip_active"
			}
			if !among(item.Overlap, "skip_active", "skip_unfinished") {
				return item, invalid("invalid_overlap", "重叠策略无效")
			}
		} else if item.Overlap != "" {
			return item, invalid("invalid_overlap", "单次计划不能指定重叠策略")
		}
	case "follow_up":
		if item.Template != nil || item.Overlap != "" || (item.WorkID == "") != (q.Initial != nil) {
			return item, invalid("invalid_follow_up", "请指定一项已有工作或一份提前建单内容")
		}
		if q.Initial != nil && (item.Rule.Kind != "once" || item.Status != "active" || q.WorkRevision != 0) {
			return item, invalid("invalid_initial_work", "提前建单仅支持直接启用的单次跟进")
		}
		if item.Instruction == "" || len(item.Instruction) > 64<<10 {
			return item, invalid("invalid_instruction", "请填写跟进要求，限 64 KiB")
		}
		if item.Rule.Kind == "cron" && item.Rule.EndDate == "" {
			return item, invalid("end_date_required", "周期跟进须指定结束日")
		}
	default:
		return item, invalid("invalid_schedule", "请选择新建工作或跟进原工作")
	}
	return item, nil
}

func previewSchedule(st *State, q scheduleRequest, original WorkSchedule, at time.Time) (schedulePreview, error) {
	p := schedulePreview{Now: at, Warnings: []string{}}
	item, err := scheduleDraft(q, original)
	if err != nil {
		return p, err
	}
	cal, err := parseScheduleRule(item.Rule)
	if err != nil {
		return p, err
	}
	p.calendar = cal
	manual := q.Operation == "run-now"
	first := cal.next(item.after(at))
	if manual {
		if st.ScheduleDisabled {
			return p, conflict("schedules_disabled", "全局定时派发已停用")
		}
		if item.Next == nil || !item.Next.After(at) {
			return p, conflict("schedule_due", "本期已到，请先等待自动派发")
		}
		first = at
		p.Times = []time.Time{at}
	} else {
		if first.IsZero() {
			return p, invalid("no_future_occurrence", "没有未来的计划时间，请重新选择时间或延长截止日")
		}
		week := at.In(cal.location).AddDate(0, 0, 7)
		for next := first; !next.IsZero() && (len(p.Times) < 5 || !next.After(week)); next = cal.next(next) {
			if len(p.Times) < 5 {
				p.Times = append(p.Times, next)
			}
			if !next.After(week) {
				p.WeekCount++
			}
		}
		item.Next = nil
		if item.Status == "active" {
			item.Next = &first
		}
	}
	if !manual && st.ScheduleDisabled {
		p.Warnings = append(p.Warnings, "全局定时派发已关闭，停用期间不会触发或补发")
	}
	if item.Rule.Kind == "once" {
		p.Warnings = append(p.Warnings, "最晚允许派发至 "+first.Add(onceGrace).In(cal.location).Format("2006-01-02 15:04 -07:00"))
	} else {
		p.Warnings = append(p.Warnings, "服务恢复时最多补发最近一期，迟到超过 5 分钟将跳过")
	}

	codex := item.usesCodex(st, q.Initial)
	c := st.Settings.Codex
	p.CodexSubscription = codex && c.AuthMode == "chatgpt"
	if p.CodexSubscription {
		if !c.ownedBy(st) {
			return p, forbidden()
		}
		p.Warnings = append(p.Warnings, "自动派发将使用你的 ChatGPT 订阅额度，执行环境与工具仍按普通共享权限检查")
	}
	// Only a complete template review signs the target. Resuming an old
	// plan or requesting a manual occurrence cannot create a new grant.
	if q.Operation == "create" || q.Operation == "update" {
		item.CodexGrant = nil
		if codex {
			item.CodexGrant = automationSigner(st)
		}
	} else if q.Operation == "resume" && !p.CodexSubscription {
		if g := item.CodexGrant; g != nil && (!codex || g.ID != st.Principal.ID || g.Version != st.Principal.AuthVersion) {
			item.CodexGrant = nil
		}
	}
	principal, err := automationPrincipal(st, codex, item.CodexGrant)
	if err != nil {
		return p, err
	}
	saved := st.Principal
	st.Principal = principal
	defer func() { st.Principal = saved }()
	local := first.In(cal.location)
	var t Target
	var w Work
	switch {
	case item.Action == "create_work":
		if st.Routing != nil && !v2(st) && st.Routing.Ref[1] == "" {
			return p, invalid("launcher_missing", "未配置执行启动器")
		}
		_, w, t, err = scheduleAssignment(st, *item.Template, local, false)
		if err != nil {
			return p, err
		}
		p.First = &w
	case q.Initial != nil:
		initial, draft, _, e := scheduleAssignment(st, *q.Initial, local, true)
		if e != nil {
			return p, e
		}
		w = draft
		p.First, p.initial = &w, &initial
	default:
		var ok bool
		w, ok = st.Works[item.WorkID]
		if !ok {
			return p, missing()
		}
		if q.Operation != "resume" {
			if err = revision(w.Revision, q.WorkRevision); err != nil {
				return p, err
			}
		}
		if item.Status == "active" {
			for _, other := range st.Schedules {
				if other.ID != item.ID && other.WorkID == w.ID && other.Status == "active" {
					return p, conflict("follow_up_exists", "此工作已有启用的跟进，请编辑或暂停原计划")
				}
			}
		}
	}
	if item.Action == "follow_up" {
		p.Instruction, err = scheduleExpand(item.Instruction, local)
		if err != nil {
			return p, err
		}
		item.Target, t, err = followUpTarget(st, w)
		if err != nil {
			return p, err
		}
		if t.Warning != "" {
			p.Warnings = append(p.Warnings, t.Warning)
		}
	}
	p.Targets = []Target{t}
	item.AssigneeID, item.AssigneeType = w.AssigneeID, w.AssigneeType
	if item.ID != "" || item.WorkID != "" {
		p.scheduleBlocks = indexSchedules(st).blocks(st, item)
	}
	if manual && p.reason() != "" {
		p.Warnings = append(p.Warnings, p.reason()+"，当前不能额外派发")
	}
	// Manual previews show a live timestamp. Hash the underlying template
	// and the next normal slot, not the changing preview clock.
	anchor := item.Next
	if !manual {
		anchor = &first
	}
	var authRevision int
	if codex {
		authRevision = c.Revision
	}
	p.Revision = digest([]any{q.Operation, item.ID, item.Revision, item.Name, item.Action, item.Status, item.Rule, item.Overlap, item.Template, item.CodexGrant, authRevision,
		item.WorkID, item.Target, item.Instruction, q.Initial, anchor, preview(w, p.Targets), st.ScheduleControlRevision})
	p.schedule = item
	return p, nil
}

func scheduleInputError(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "unknown field") {
		return invalid("unknown_field", "计划包含不支持的字段")
	}
	return invalid("invalid_schedule", "计划字段格式不正确")
}
