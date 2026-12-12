package frigate

import (
	"encoding/json"
	"net/url"
	"time"
)

// Operators need enough information to verify an execution, without access to
// another person's debug prompt, transcript, account or runtime session.
type resolutionView struct {
	ID              string     `json:"id"`
	Purpose         string     `json:"purpose"`
	Instance        string     `json:"execution_instance"`
	Status          string     `json:"status"`
	Observation     string     `json:"execution_observation"`
	Created         time.Time  `json:"created_at"`
	CancelRequested *time.Time `json:"cancellation_requested_at,omitempty"`
}

func projectResolution(r Run) resolutionView {
	return resolutionView{ID: r.ID, Purpose: r.Purpose, Instance: r.Instance, Status: r.Status, Observation: r.Observation, Created: r.Created, CancelRequested: r.CancelRequested}
}
func unknownRuns(st *State, q url.Values) any {
	runs := things(st.Runs, func(r Run) bool { return r.Observation == "unknown" && active(r) }, func(r Run) time.Time { return r.Created }, func(r Run) string { return r.ID })
	rows := make([]resolutionView, 0, len(runs))
	for _, r := range runs {
		rows = append(rows, projectResolution(r))
	}
	return page(rows, q, func(v resolutionView) string { return v.ID })
}

type cleanupView struct {
	ID       string    `json:"id"`
	Status   string    `json:"status"`
	Attempts int       `json:"attempts"`
	Next     time.Time `json:"next"`
}

func sessionCleanup(st *State, method string, path []string, q url.Values, raw json.RawMessage) (any, error) {
	if method == "GET" && len(path) == 2 {
		rows := map[string]cleanupView{}
		for key, job := range st.Cleanup {
			rows[key] = cleanupView{key, job.Status, job.Attempts, job.Next}
		}
		return settingPage(rows, q, nil, func(v cleanupView) string { return v.ID }), nil
	}
	if method != "POST" || len(path) != 4 || path[3] != "retry" {
		return nil, missing()
	}
	if err := strictSetting(raw, &struct{}{}); err != nil {
		return nil, err
	}
	key := path[2]
	job, ok := st.Cleanup[key]
	if !ok {
		return nil, missing()
	}
	if job.Status != "failed" {
		return nil, conflict("cleanup_pending", "此清理任务尚未失败")
	}
	job.Next = now()
	job.Attempts = 0
	job.Status = "pending"
	st.Cleanup[key] = job
	st.auditSetting("cleanup.retry", key, 0)
	return cleanupView{key, job.Status, job.Attempts, job.Next}, nil
}
