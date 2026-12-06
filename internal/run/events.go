package run

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"stravin.dev/platform/pkg/events"
)

const (
	// StreamRun is the NATS JetStream stream for stravin-run domain events.
	StreamRun = "STRAVIN_RUN"

	EventJobQueued          = "run.job.queued"
	EventVerdictRecorded    = "run.verdict.recorded"
	EventRunCompleted       = "run.completed"
	EventChecksStateUpdated = "run.checks_state.updated"
)

// JobQueuedPayload is emitted on run.job.queued for third-party microVM autoscalers.
// Per ADR-0002 & ADR-0005, it MUST NEVER contain Git tokens or runner secrets.
type JobQueuedPayload struct {
	RunID      string   `json:"run_id"`
	JobID      string   `json:"job_id"`
	AttemptID  string   `json:"attempt_id"`
	RunnerPool string   `json:"runner_pool"`
	Labels     []string `json:"labels"`
	Region     string   `json:"region"`
}

// VerdictRecordedPayload is emitted on run.verdict.recorded for Review and Gate consumers.
type VerdictRecordedPayload struct {
	VerdictID          string             `json:"verdict_id"`
	RunID              string             `json:"run_id"`
	BatchRunID         string             `json:"batch_run_id,omitempty"`
	QueueEntryID       string             `json:"queue_entry_id,omitempty"`
	CommitOID          string             `json:"commit_oid"`
	TreeOID            string             `json:"tree_oid"`
	CheckName          string             `json:"check_name"`
	AppID              string             `json:"app_id"`
	RunnerPool         string             `json:"runner_pool"`
	RunnerPoolClass    RunnerPoolClass    `json:"runner_pool_class"`
	WorkflowPath       string             `json:"workflow_path"`
	WorkflowSource     WorkflowSourceKind `json:"workflow_source"`
	WorkflowSourceOID  string             `json:"workflow_source_oid"`
	TriggerEvent       string             `json:"trigger_event,omitempty"`
	CheckBindingDigest string             `json:"check_binding_digest"`
	PolicyVersion      string             `json:"policy_version"`
	Conclusion         Conclusion         `json:"conclusion"`
	ReusedFromTreeOID  bool               `json:"reused_from_tree_oid"`
	ChecksStateRev     int64              `json:"checks_state_rev,omitempty"`
}

// ChecksStateUpdatedPayload is emitted on run.checks_state.updated whenever check state changes
// on a commit, allowing Gate's NATS consumer to maintain a Valkey checks_state_rev pointer.
type ChecksStateUpdatedPayload struct {
	CommitOID          string             `json:"commit_oid"`
	ChecksStateRev     int64              `json:"checks_state_rev"`
	RunID              string             `json:"run_id,omitempty"`
	CheckName          string             `json:"check_name,omitempty"`
	Conclusion         Conclusion         `json:"conclusion,omitempty"`
	CheckBindingDigest string             `json:"check_binding_digest,omitempty"`
	WorkflowSource     WorkflowSourceKind `json:"workflow_source,omitempty"`
	RunnerPoolClass    RunnerPoolClass    `json:"runner_pool_class,omitempty"`
}

// RunCompletedPayload is emitted on run.completed when a workflow run reaches a terminal state.
type RunCompletedPayload struct {
	RunID      string     `json:"run_id"`
	CommitOID  string     `json:"commit_oid"`
	TreeOID    string     `json:"tree_oid"`
	Status     RunStatus  `json:"status"`
	Conclusion Conclusion `json:"conclusion"`
}

// RunEventPublisher wraps pkg/events.Publisher for STRAVIN_RUN subjects.
type RunEventPublisher struct {
	pub events.Publisher
}

// NewRunEventPublisher creates a publisher targeting STRAVIN_RUN subjects.
func NewRunEventPublisher(pub events.Publisher) *RunEventPublisher {
	return &RunEventPublisher{pub: pub}
}

// Publish emits an envelope on stravin.run.<tenant_id>.<repo_id>.<eventType>.
func (p *RunEventPublisher) Publish(ctx context.Context, eventType, eventID, tenantID, repoID, actorID string, payload any) error {
	if p == nil || p.pub == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal %s payload: %w", eventType, err)
	}
	subject := fmt.Sprintf("stravin.run.%s.%s.%s", tenantID, repoID, eventType)
	env := events.Envelope{
		EventID:    eventID,
		EventType:  eventType,
		TenantID:   tenantID,
		RepoID:     repoID,
		ActorID:    actorID,
		OccurredAt: time.Now().UTC(),
		Payload:    raw,
	}
	return p.pub.Publish(ctx, subject, env)
}
