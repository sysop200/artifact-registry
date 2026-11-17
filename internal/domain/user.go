package domain

import (
	"time"

	"github.com/google/uuid"
)

// Role определяет уровень доступа пользователя или токена к реестру.
type Role string

const (
	RoleAdmin      Role = "admin"      // Полный доступ к конфигурации, пользователям и всем артефактам
	RoleMaintainer Role = "maintainer" // Загрузка, удаление и чтение артефактов
	RoleDeveloper  Role = "developer"  // Загрузка и чтение артефактов (без права удаления)
	RoleReader     Role = "reader"     // Доступ только на чтение/скачивание
	RoleAnonymous  Role = "anonymous"  // Неаутентифицированный клиент (только чтение при разрешенном доступе)
)

// User представляет учетную запись в системе.
type User struct {
	ID                 uuid.UUID `json:"id"`
	Username           string    `json:"username"`
	PasswordHash       string    `json:"-"`
	Email              string    `json:"email"`
	Role               Role      `json:"role"`
	IsActive           bool      `json:"is_active"`
	MustChangePassword bool      `json:"must_change_password"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// Token представляет Personal Access Token (PAT) для CI/CD систем и CLI утилит.
type Token struct {
	ID        uuid.UUID  `json:"id"`
	UserID    uuid.UUID  `json:"user_id"`
	Name      string     `json:"name"`
	TokenHash string     `json:"-"`
	Role      Role       `json:"role"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// Actor представляет текущего субъекта, выполняющего HTTP-запрос.
type Actor struct {
	UserID             *uuid.UUID
	Username           string
	Role               Role
	MustChangePassword bool
	IsAnonymous        bool
}
