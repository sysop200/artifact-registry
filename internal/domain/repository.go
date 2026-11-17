package domain

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// RepositoryType определяет тип репозитория (по аналогии с Sonatype Nexus).
type RepositoryType string

const (
	RepoTypeHosted RepositoryType = "hosted" // Локальное хранилище собственных пакетов
	RepoTypeProxy  RepositoryType = "proxy"  // Прокси и локальный кэш внешних реестров
	RepoTypeGroup  RepositoryType = "group"  // Виртуальное объединение нескольких репозиториев
)

// Repository описывает сущность конфигурации конкретного репозитория.
type Repository struct {
	ID              uuid.UUID      `json:"id"`
	Key             string         `json:"key"`             // Уникальный идентификатор репозитория
	Format          string         `json:"format"`          // Формат пакетов: docker, npm, pypi, deb, rpm и т.д.
	Type            RepositoryType `json:"type"`            // hosted, proxy, group
	IsImmutable     bool           `json:"is_immutable"`    // Запрет перезаписи версий/релизов
	AllowAnonymous  bool           `json:"allow_anonymous"` // Разрешить анонимное чтение для этого репозитория
	UpstreamURL     string         `json:"upstream_url"`    // Базовый URL для proxy-репозиториев
	GroupMemberKeys []string       `json:"group_member_keys,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

// Ошибки репозиторного движка и безопасности
var (
	ErrArtifactAlreadyExists = errors.New("artifact already exists and repository is immutable")
	ErrArtifactNotFound      = errors.New("artifact not found")
	ErrRepositoryNotFound    = errors.New("repository not found")
	ErrUnauthorized          = errors.New("authentication required")
	ErrForbidden             = errors.New("access denied")
	ErrPasswordChangeReq     = errors.New("password change required before performing this operation")
)
