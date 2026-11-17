package domain

import (
	"time"

	"github.com/google/uuid"
)

// AuditAction определяет тип зафиксированного действия в системе.
type AuditAction string

const (
	AuditActionDownload AuditAction = "DOWNLOAD"
	AuditActionUpload   AuditAction = "UPLOAD"
	AuditActionDelete   AuditAction = "DELETE"
	AuditActionLogin    AuditAction = "LOGIN"
)

// AuditEvent представляет неизменяемую запись в журнале аудита.
type AuditEvent struct {
	ID             uuid.UUID   `json:"id"`
	Timestamp      time.Time   `json:"timestamp"`
	ActorID        *uuid.UUID  `json:"actor_id,omitempty"` // ID пользователя или токена (nil для анонимного)
	ActorUsername  string      `json:"actor_username"`
	Action         AuditAction `json:"action"`
	RepositoryKey  string      `json:"repository_key"`
	ArtifactSHA256 string      `json:"artifact_sha256,omitempty"`
	Path           string      `json:"path"`
	ClientIP       string      `json:"client_ip"`
	UserAgent      string      `json:"user_agent"`
}
