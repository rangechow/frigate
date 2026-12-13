package frigate

import (
	"crypto/cipher"
	"time"
)

// Principal is populated by the HTTP boundary. Only the identity and resource
// scope follow an execution. A process never inherits browser privileges.
type Principal struct {
	AuthVersion    string `json:"auth_version"`
	Name           string `json:"name"`
	Username       string `json:"username,omitempty"`
	Source         string `json:"source"`
	Mode           string `json:"mode"`
	Role           string `json:"role"`
	LoggedIn       bool   `json:"logged_in"`
	CanWrite       bool   `json:"can_write"`
	CanAutomate    bool   `json:"can_automate"`
	CanControl     bool   `json:"can_control"`
	Initialized    bool   `json:"initialized"`
	AccessRevision int    `json:"access_revision"`
	SetupMethod    string `json:"setup_method"`
	ID             string `json:"id"`
	Scope          string `json:"scope"`
	Admin          bool   `json:"admin"`
	CanManage      bool   `json:"can_manage"`
	CanApprove     bool   `json:"can_approve"`
	CanResolve     bool   `json:"can_resolve"`
	LoginEnabled   bool   `json:"login_enabled"`
}

// Deployment is immutable after startup. It is never part of the workspace.
type Deployment struct {
	Resources                                                  []Resource
	Roots, Profiles, Endpoints, CredentialEnvs, DSHCredentials []string
	MaxConcurrency, MaxTimeout, Protocol                       int
	codexBin, codexFingerprint                                 string
	codexAccounts                                              *codexAccounts
	adminPassword, gatewayToken                                string
	gatewayUsers                                               map[string]string
	tlsProxy                                                   bool
	vaultDir                                                   string
	vault                                                      cipher.AEAD
}

type SettingsState struct {
	Runtime      RuntimeSettings
	Codex        CodexSettings
	Providers    map[string]ProviderSetting
	Models       map[string]ModelSetting
	Environments map[string]EnvironmentSetting
	Credentials  map[string]CredentialSetting
	Operations   map[string]CredentialOperation
	Checks       map[string]SettingCheck
	Audit        []SettingAudit
}

type RuntimeSettings struct {
	Revision           int    `json:"revision"`
	Protocol           int    `json:"protocol"`
	Profile            string `json:"profile_ref"`
	DefaultModel       string `json:"default_model_ref"`
	DefaultEnvironment string `json:"default_environment_ref"`
	Concurrency        int    `json:"concurrency"`
	Timeout            int    `json:"timeout_seconds"`
}

type ProviderSetting struct {
	Ref        string `json:"ref"`
	Name       string `json:"name"`
	Revision   int    `json:"revision"`
	Enabled    bool   `json:"enabled"`
	Endpoint   string `json:"endpoint"`
	Credential string `json:"credential_ref"`
}
type OptionSchema struct {
	Type string   `json:"type"`
	Enum []string `json:"enum"`
}
type ModelSetting struct {
	Ref            string                  `json:"ref"`
	Engine         string                  `json:"engine,omitempty"`
	AuthMode       string                  `json:"auth_mode,omitempty"`
	OwnerID        string                  `json:"owner_id,omitempty"`
	Name           string                  `json:"name"`
	Revision       int                     `json:"revision"`
	Enabled        bool                    `json:"enabled"`
	Provider       string                  `json:"provider_ref,omitempty"`
	ModelID        string                  `json:"model_id"`
	OptionsSchema  map[string]OptionSchema `json:"options_schema,omitempty"`
	LastCheck      *SettingCheck           `json:"last_check,omitempty"`
	CodexLastCheck *SettingCheck           `json:"codex_last_check,omitempty"`
}
type EnvironmentSetting struct {
	Ref            string        `json:"ref"`
	Name           string        `json:"name"`
	Revision       int           `json:"revision"`
	Enabled        bool          `json:"enabled"`
	Kind           string        `json:"kind"`
	Workspace      string        `json:"workspace_ref"`
	Root           string        `json:"root"`
	Directory      string        `json:"default_directory"`
	Cwd            string        `json:"cwd,omitempty"`
	Access         string        `json:"access"`
	Capacity       int           `json:"capacity"`
	Scope          string        `json:"scope"`
	LastCheck      *SettingCheck `json:"last_check,omitempty"`
	CodexLastCheck *SettingCheck `json:"codex_last_check,omitempty"`
}

func (e EnvironmentSetting) Allows(p Principal) bool {
	return e.Enabled && (e.Scope == "all" || e.Scope == "" || (e.Scope == "admin" && p.Scope == "admin"))
}

type CredentialSetting struct {
	Ref              string     `json:"ref"`
	Name             string     `json:"name"`
	Revision         int        `json:"revision"`
	Enabled          bool       `json:"enabled"`
	Purpose          string     `json:"purpose"`
	Source           string     `json:"source"`
	SourceRef        string     `json:"source_ref,omitempty"`
	Endpoint         string     `json:"endpoint,omitempty"`
	Configured       bool       `json:"configured"`
	Writable         bool       `json:"writable"`
	RotatedAt        *time.Time `json:"rotated_at,omitempty"`
	ReferenceCount   int        `json:"reference_count"`
	ActiveOperation  string     `json:"active_operation,omitempty"`
	PendingOperation string     `json:"pending_operation,omitempty"`
	Deleting         bool       `json:"deleting,omitempty"`
}
type CredentialOperation struct {
	ID          string    `json:"operation_id"`
	Ref         string    `json:"ref"`
	Status      string    `json:"status"`
	Revision    int       `json:"revision"`
	Created     time.Time `json:"created_at"`
	Message     string    `json:"message"`
	PrincipalID string    `json:"principal_id"`
}
type SettingCheck struct {
	ID             string            `json:"id"`
	Engine         string            `json:"engine,omitempty"`
	AuthMode       string            `json:"auth_mode,omitempty"`
	Kind           string            `json:"kind"`
	Ref            string            `json:"ref"`
	Status         string            `json:"status"`
	Code           string            `json:"code,omitempty"`
	Message        string            `json:"message,omitempty"`
	Created        time.Time         `json:"created_at"`
	CheckedAt      *time.Time        `json:"checked_at,omitempty"`
	Versions       map[string]string `json:"versions,omitempty"`
	Capabilities   []string          `json:"capabilities,omitempty"`
	ConfigRevision string            `json:"config_revision"`
	PrincipalID    string            `json:"principal_id"`
}
type SettingAudit struct {
	Actor    string    `json:"actor"`
	Action   string    `json:"action"`
	Ref      string    `json:"ref"`
	Revision int       `json:"revision"`
	Created  time.Time `json:"created_at"`
}

func (st *State) auditSetting(action, ref string, rev int) {
	st.Settings.Audit = append(st.Settings.Audit, SettingAudit{Actor: st.Principal.ID, Action: action, Ref: ref, Revision: rev, Created: now()})
}
