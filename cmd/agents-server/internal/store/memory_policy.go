package store

// The memory scope kinds, and who wrote a row.
const (
	MemoryScopeGlobal  = "global"
	MemoryScopeUser    = "user"
	MemoryScopeAgent   = "agent"
	MemoryScopeSession = "session"
	MemoryScopeChat    = "chat"
	MemoryScopeIMAgent = "im_agent"

	MemoryWrittenByUser  = "user"
	MemoryWrittenByModel = "model"
)

// ApprovedPlanKey is the session memory an approved plan is kept under, and
// ApprovedPlanSource its Metadata; the workbench writes it, the model only
// reads it (invariant 87).
const (
	ApprovedPlanKey    = "approved-plan.md"
	ApprovedPlanSource = "plan_approval"
)

// ChecklistKey is the session memory a run's todo_write keeps its latest
// list under, and ChecklistSource its Metadata.
const (
	ChecklistKey    = "checklist.md"
	ChecklistSource = "checklist"
)

// Who may write a scope over the API.
const (
	MemoryWriteAdmin           = "admin"
	MemoryWriteSelf            = "self"
	MemoryWriteAgentEditor     = "agent_editor"
	MemoryWriteSessionOwner    = "session_owner"
	MemoryWriteChatOwner       = "chat_owner"
	MemoryWriteConnectionOwner = "connection_owner"
)

// MemoryPolicy is one scope kind's API-write rule and limits (invariant 64).
type MemoryPolicy struct {
	// Write names who may write the scope over the API.
	Write string
	// MaxBytes caps one memory's content, MaxKeys the memories of one scope.
	MaxBytes int
	MaxKeys  int
	// MaxIndexBytes applies only to the root MEMORY.md. Zero uses MaxBytes.
	MaxIndexBytes int
}

// MemoryPolicies is the matrix by scope kind; a kind it lacks is no scope.
var MemoryPolicies = map[string]MemoryPolicy{
	MemoryScopeGlobal:  {Write: MemoryWriteAdmin, MaxBytes: 64 << 10, MaxKeys: 200, MaxIndexBytes: 8 << 10},
	MemoryScopeUser:    {Write: MemoryWriteSelf, MaxBytes: 64 << 10, MaxKeys: 200, MaxIndexBytes: 8 << 10},
	MemoryScopeAgent:   {Write: MemoryWriteAgentEditor, MaxBytes: 64 << 10, MaxKeys: 200, MaxIndexBytes: 8 << 10},
	MemoryScopeIMAgent: {Write: MemoryWriteConnectionOwner, MaxBytes: 64 << 10, MaxKeys: 200, MaxIndexBytes: 8 << 10},
	MemoryScopeChat:    {Write: MemoryWriteChatOwner, MaxBytes: 64 << 10, MaxKeys: 200, MaxIndexBytes: 8 << 10},
	MemoryScopeSession: {Write: MemoryWriteSessionOwner, MaxBytes: 1_000_000, MaxKeys: 100},
}
