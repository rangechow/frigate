package frigate

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type Identity struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Avatar      string   `json:"avatar_ref,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

type ResourceBinding struct {
	Ref     string         `json:"ref"`
	Version string         `json:"version,omitempty"`
	Options map[string]any `json:"options,omitempty"`
}

type Execution struct {
	Engine      string `json:"engine,omitempty"`
	Profile     string `json:"profile,omitempty"`
	Target      string `json:"target,omitempty"`
	Directory   string `json:"directory,omitempty"`
	Timeout     int    `json:"timeout_seconds,omitempty"`
	Concurrency int    `json:"concurrency,omitempty"`
}

type Spec struct {
	Identity     Identity          `json:"identity"`
	Instructions string            `json:"instructions"`
	Model        ResourceBinding   `json:"model"`
	Skills       []ResourceBinding `json:"skills,omitempty"`
	MCP          []ResourceBinding `json:"mcp,omitempty"`
	Knowledge    []ResourceBinding `json:"knowledge,omitempty"`
	Execution    Execution         `json:"execution"`
	Memory       ResourceBinding   `json:"memory"`
	Extensions   map[string]any    `json:"extensions,omitempty"`
}

type Agent struct {
	CreatedBy string    `json:"created_by,omitempty"`
	UpdatedBy string    `json:"updated_by,omitempty"`
	ID        string    `json:"id"`
	Published string    `json:"published_version_id,omitempty"`
	Revision  int       `json:"revision"`
	Archived  bool      `json:"archived"`
	Created   time.Time `json:"created_at"`
}

type Draft struct {
	AgentID  string    `json:"agent_id"`
	Base     string    `json:"based_on_version_id,omitempty"`
	Revision int       `json:"revision"`
	Spec     Spec      `json:"spec"`
	Updated  time.Time `json:"updated_at"`
}

type Version struct {
	PublishedBy string    `json:"published_by,omitempty"`
	ID          string    `json:"id"`
	AgentID     string    `json:"agent_id"`
	Number      int       `json:"version_no"`
	Schema      int       `json:"spec_schema_version"`
	Spec        Spec      `json:"spec"`
	Published   time.Time `json:"published_at"`
}

type Member struct {
	AgentID string `json:"agent_id"`
	Role    string `json:"role_description"`
}

type Team struct {
	CreatedBy    string    `json:"created_by,omitempty"`
	UpdatedBy    string    `json:"updated_by,omitempty"`
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	Instructions string    `json:"instructions"`
	Avatar       string    `json:"avatar_ref,omitempty"`
	Leader       string    `json:"leader_agent_id"`
	Members      []Member  `json:"members"`
	Revision     int       `json:"revision"`
	Archived     bool      `json:"archived"`
	Created      time.Time `json:"created_at"`
}

type Reference struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Value string `json:"content_or_ref"`
}
type Work struct {
	CreatedBy    string          `json:"created_by,omitempty"`
	UpdatedBy    string          `json:"updated_by,omitempty"`
	Schedule     *ScheduleOrigin `json:"schedule,omitempty"`
	FollowUp     *FollowUpRef    `json:"follow_up,omitempty"`
	Webhook      *WebhookInput   `json:"webhook,omitempty"`
	Environment  string          `json:"environment_ref,omitempty"`
	Directory    string          `json:"directory,omitempty"`
	ID           string          `json:"id"`
	Identifier   string          `json:"identifier"`
	Title        string          `json:"title"`
	Description  string          `json:"description"`
	Acceptance   string          `json:"acceptance_criteria"`
	Status       string          `json:"status"`
	Priority     string          `json:"priority"`
	AssigneeType string          `json:"assignee_type"`
	AssigneeID   string          `json:"assignee_id"`
	Parent       string          `json:"parent_work_id,omitempty"`
	Binding      string          `json:"owner_binding_id,omitempty"`
	Independent  bool            `json:"independent_binding,omitempty"`
	Epoch        int             `json:"execution_epoch"`
	Inputs       []Reference     `json:"inputs,omitempty"`
	Result       string          `json:"result_comment_id,omitempty"`
	Revision     int             `json:"revision"`
	Archived     bool            `json:"archived"`
	Created      time.Time       `json:"created_at"`
	Updated      time.Time       `json:"updated_at"`
}

type Artifact struct {
	ID        string `json:"id"`
	WorkID    string `json:"work_id"`
	RunID     string `json:"run_id,omitempty"`
	CommentID string `json:"comment_id,omitempty"`
	Reference
	Created time.Time `json:"created_at"`
}

type Binding struct {
	AuthVersion string            `json:"authorization_version,omitempty"`
	Actor       string            `json:"principal_id,omitempty"`
	AuthScope   string            `json:"permission_scope,omitempty"`
	ID          string            `json:"id"`
	WorkID      string            `json:"scope_work_id"`
	Scope       string            `json:"owner_generation,omitempty"`
	Source      string            `json:"source_binding_id,omitempty"`
	Kind        string            `json:"kind"`
	OwnerType   string            `json:"owner_type"`
	OwnerID     string            `json:"owner_id"`
	Team        *Team             `json:"team_snapshot,omitempty"`
	Versions    map[string]string `json:"versions"`
	Created     time.Time         `json:"created_at"`
}

type Mention struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type Comment struct {
	AuthorName string            `json:"author_name,omitempty"`
	CanEdit    bool              `json:"can_edit,omitempty"`
	ID         string            `json:"id"`
	WorkID     string            `json:"work_id"`
	Parent     string            `json:"parent_comment_id,omitempty"`
	AuthorType string            `json:"author_type"`
	AuthorID   string            `json:"author_id,omitempty"`
	RunID      string            `json:"run_id,omitempty"`
	Body       string            `json:"content"`
	Kind       string            `json:"comment_type"`
	Mentions   []Mention         `json:"mentions,omitempty"`
	Suppress   []string          `json:"suppress_agent_ids,omitempty"`
	Selected   map[string]string `json:"selected_target_contexts,omitempty"`
	Revision   int               `json:"revision"`
	Removed    bool              `json:"deleted,omitempty"`
	Created    time.Time         `json:"created_at"`
}

type Activity struct {
	ActorName string    `json:"actor_name,omitempty"`
	ID        string    `json:"id"`
	WorkID    string    `json:"work_id"`
	TeamID    string    `json:"team_id,omitempty"`
	RunID     string    `json:"run_id,omitempty"`
	Type      string    `json:"type"`
	Detail    string    `json:"detail"`
	Created   time.Time `json:"created_at"`
}

type DebugSession struct {
	OwnerID  string     `json:"owner_id,omitempty"`
	Plan     *Selection `json:"plan_snapshot,omitempty"`
	ID       string     `json:"id"`
	AgentID  string     `json:"agent_id"`
	Revision int        `json:"draft_revision"`
	Spec     Spec       `json:"spec_snapshot"`
	Closed   bool       `json:"closed"`
	Created  time.Time  `json:"created_at"`
}

type Run struct {
	ActorName         string          `json:"actor_name,omitempty"`
	AuthVersion       string          `json:"authorization_version,omitempty"`
	CanRetry          *bool           `json:"can_retry,omitempty"`
	Schedule          *ScheduleOrigin `json:"schedule,omitempty"`
	FollowUp          *FollowUpTarget `json:"follow_up_target,omitempty"`
	TranscriptCleared *time.Time      `json:"transcript_cleared_at,omitempty"`
	Protocol          int             `json:"protocol,omitempty"`
	Launcher          string          `json:"launcher_ref,omitempty"`
	Actor             string          `json:"principal_id,omitempty"`
	AuthScope         string          `json:"permission_scope,omitempty"`
	Triggers          []Trigger       `json:"triggers,omitempty"`
	Plan              *ExecutionPlan  `json:"plan_snapshot,omitempty"`
	Actual            *Actual         `json:"actual,omitempty"`
	Fingerprint       string          `json:"environment_fingerprint,omitempty"`
	Accepted          *time.Time      `json:"accepted_at,omitempty"`
	RuntimeMessage    string          `json:"runtime_message_id,omitempty"`
	Interactions      []Interaction   `json:"interactions,omitempty"`
	WaitReason        string          `json:"wait_reason,omitempty"`
	ResolvedBy        string          `json:"resolved_by,omitempty"`
	ID                string          `json:"id"`
	Purpose           string          `json:"purpose"`
	WorkID            string          `json:"work_id,omitempty"`
	DebugID           string          `json:"debug_session_id,omitempty"`
	AgentID           string          `json:"agent_id"`
	VersionID         string          `json:"agent_version_id,omitempty"`
	VersionNo         int             `json:"version_no,omitempty"`
	Binding           string          `json:"binding_id,omitempty"`
	TeamID            string          `json:"team_id,omitempty"`
	Leader            bool            `json:"is_leader_run,omitempty"`
	Thread            string          `json:"thread_id,omitempty"`
	Trigger           string          `json:"trigger_type"`
	CommentID         string          `json:"trigger_comment_id,omitempty"`
	Covered           []string        `json:"covered_comment_ids,omitempty"`
	Attempt           int             `json:"attempt"`
	RetryOf           string          `json:"retry_of_run_id,omitempty"`
	Status            string          `json:"status"`
	Observation       string          `json:"execution_observation,omitempty"`
	Instance          string          `json:"execution_instance,omitempty"`
	Epoch             int             `json:"execution_epoch,omitempty"`
	Config            Spec            `json:"config_snapshot"`
	Input             *RunInput       `json:"input_snapshot,omitempty"`
	Message           string          `json:"debug_message,omitempty"`
	Session           string          `json:"session_id,omitempty"`
	Fresh             bool            `json:"fresh_session,omitempty"`
	Result            string          `json:"result,omitempty"`
	Error             string          `json:"error,omitempty"`
	Reason            string          `json:"failure_reason,omitempty"`
	CancelRequested   *time.Time      `json:"cancellation_requested_at,omitempty"`
	CancelledBy       string          `json:"cancelled_by,omitempty"`
	Created           time.Time       `json:"created_at"`
	Dispatched        *time.Time      `json:"dispatched_at,omitempty"`
	Started           *time.Time      `json:"started_at,omitempty"`
	Ended             *time.Time      `json:"completed_at,omitempty"`
}

type RunInput struct {
	RunID     string            `json:"run_id"`
	Purpose   string            `json:"purpose"`
	Config    Spec              `json:"config"`
	Work      *Work             `json:"work,omitempty"`
	Comments  []Comment         `json:"comments,omitempty"`
	Children  []Work            `json:"children,omitempty"`
	Artifacts []Artifact        `json:"artifacts,omitempty"`
	Team      *Team             `json:"team,omitempty"`
	Versions  map[string]string `json:"agent_versions,omitempty"`
	AgentID   string            `json:"agent_id"`
	Leader    bool              `json:"leader"`
	Protocol  string            `json:"collaboration_protocol,omitempty"`
	Message   string            `json:"message,omitempty"`
	Session   string            `json:"session_id,omitempty"`
}

type Event struct {
	Sequence int       `json:"sequence"`
	Type     string    `json:"type"`
	Data     any       `json:"payload"`
	Created  time.Time `json:"created_at"`
}

type Receipt struct {
	Hash   string
	Status int
	Body   json.RawMessage
}

type State struct {
	Access                  AccessState
	Schedules               map[string]WorkSchedule    `json:",omitempty"`
	ScheduleRecords         []ScheduleRecord           `json:"-"`
	ScheduleDisabled        bool                       `json:",omitempty"`
	ScheduleControlRevision int                        `json:",omitempty"`
	Webhooks                map[string]webhookEndpoint `json:",omitempty"`
	HookQueue               []WebhookInput             `json:",omitempty"`
	HookRecords             []HookRecord               `json:"-"`
	PruneEvents             []string                   `json:"-"`
	Occupied                map[string]EnvironmentSetting
	Settings                SettingsState
	Principal               Principal      `json:"-"`
	Resources               []Resource     `json:"-"`
	Routing                 *Routing       `json:"-"`
	PendingEvents           []pendingEvent `json:"-"`
	Pins                    map[string]map[string]Selection
	Sessions                map[string]SessionRecord
	Operations              map[string]Operation
	Answers                 map[string]Answer
	Cleanup                 map[string]CleanupJob
	Number                  int
	Agents                  map[string]Agent
	Drafts                  map[string]Draft
	Versions                map[string]Version
	Teams                   map[string]Team
	Works                   map[string]Work
	Bindings                map[string]Binding
	Comments                map[string]Comment
	Activities              map[string]Activity
	Artifacts               map[string]Artifact
	Debug                   map[string]DebugSession
	Runs                    map[string]Run
	Receipts                map[string]Receipt
}

func newState() *State {
	return &State{
		Schedules: map[string]WorkSchedule{},
		Webhooks:  map[string]webhookEndpoint{},
		Answers:   map[string]Answer{}, Occupied: map[string]EnvironmentSetting{},
		Pins: map[string]map[string]Selection{}, Sessions: map[string]SessionRecord{}, Operations: map[string]Operation{}, Cleanup: map[string]CleanupJob{},
		Agents: map[string]Agent{}, Drafts: map[string]Draft{}, Versions: map[string]Version{},
		Teams: map[string]Team{}, Works: map[string]Work{}, Bindings: map[string]Binding{},
		Comments: map[string]Comment{}, Activities: map[string]Activity{}, Artifacts: map[string]Artifact{},
		Debug: map[string]DebugSession{}, Runs: map[string]Run{}, Receipts: map[string]Receipt{},
	}
}

func id() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	h := hex.EncodeToString(b[:])
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[:8], h[8:12], h[12:16], h[16:20], h[20:])
}
func now() time.Time { return time.Now().UTC() }
func active(r Run) bool {
	return r.Status == "queued" || r.Status == "dispatched" || r.Status == "running"
}
func closed(w Work) bool   { return w.Status == "done" || w.Status == "cancelled" }
func norm(s string) string { return strings.TrimSpace(s) }
func among(s string, values ...string) bool {
	for _, v := range values {
		if s == v {
			return true
		}
	}
	return false
}
