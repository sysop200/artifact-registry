package rbac

import (
	"artifact-registry/internal/domain"
)

// Permission определяет тип запрашиваемой операции над ресурсом.
type Permission string

const (
	PermRead   Permission = "READ"
	PermWrite  Permission = "WRITE"
	PermDelete Permission = "DELETE"
	PermAdmin  Permission = "ADMIN"
)

// Enforcer проверяет права доступа субъекта к операции.
type Enforcer struct {
	globalAllowAnonymous bool
}

// NewEnforcer инициализирует контроллер ролевого доступа.
func NewEnforcer(globalAllowAnonymous bool) *Enforcer {
	return &Enforcer{
		globalAllowAnonymous: globalAllowAnonymous,
	}
}

// Authorize проверяет право выполнения операции над конкретным репозиторием (если repo != nil).
func (e *Enforcer) Authorize(actor *domain.Actor, perm Permission, repo *domain.Repository) error {
	if actor == nil {
		return domain.ErrUnauthorized
	}

	// Проверка анонимного субъекта
	if actor.IsAnonymous {
		if perm != PermRead {
			return domain.ErrUnauthorized
		}
		if !e.globalAllowAnonymous {
			return domain.ErrUnauthorized
		}
		if repo != nil && !repo.AllowAnonymous {
			return domain.ErrUnauthorized
		}
		return nil
	}

	// Защита от работы с устаревшим дефолтным паролем при любых операциях кроме смены пароля
	if actor.MustChangePassword && perm != PermAdmin {
		return domain.ErrPasswordChangeReq
	}

	// Проверка матрицы прав по ролям
	switch actor.Role {
	case domain.RoleAdmin:
		return nil

	case domain.RoleMaintainer:
		if perm == PermRead || perm == PermWrite || perm == PermDelete {
			return nil
		}
		return domain.ErrForbidden

	case domain.RoleDeveloper:
		if perm == PermRead || perm == PermWrite {
			return nil
		}
		return domain.ErrForbidden

	case domain.RoleReader:
		if perm == PermRead {
			return nil
		}
		return domain.ErrForbidden

	default:
		return domain.ErrForbidden
	}
}
