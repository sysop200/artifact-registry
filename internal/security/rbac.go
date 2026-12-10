package security

import (
	"fmt"
	"strings"
)

// Типы привилегий (ТЗ §4.6).
const (
	PrivilegeTypeWildcard                = "wildcard"
	PrivilegeTypeApplication             = "application"
	PrivilegeTypeRepositoryView          = "repository-view"
	PrivilegeTypeRepositoryAdmin         = "repository-admin"
	PrivilegeTypeRepositoryContentSelect = "repository-content-selector"
)

// Privilege описывает единичную привилегию в RBAC.
type Privilege struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Type        string            `json:"type"`
	Properties  map[string]string `json:"properties"`
	ReadOnly    bool              `json:"read_only"`
}

// Role описывает роль RBAC (поддерживает иерархию вложенных ролей и набор привилегий).
type Role struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Source      string   `json:"source"`
	ReadOnly    bool     `json:"read_only"`
	Privileges  []string `json:"privileges"` // имена привилегий
	Roles       []string `json:"roles"`      // имена вложенных ролей
}

// ToPermissionPatterns преобразует привилегию в один или несколько строковых паттернов формата ar:...
func (p Privilege) ToPermissionPatterns() []string {
	switch p.Type {
	case PrivilegeTypeWildcard:
		pat := strings.TrimSpace(p.Properties["pattern"])
		if pat == "" {
			return nil
		}
		return []string{pat}

	case PrivilegeTypeApplication:
		domain := defaultStar(p.Properties["domain"])
		actions := splitActions(p.Properties["actions"])
		out := make([]string, 0, len(actions))
		for _, a := range actions {
			out = append(out, fmt.Sprintf("ar:%s:%s", domain, a))
		}
		return out

	case PrivilegeTypeRepositoryView:
		format := defaultStar(p.Properties["format"])
		repo := defaultStar(p.Properties["repository"])
		actions := splitActions(p.Properties["actions"])
		out := make([]string, 0, len(actions))
		for _, a := range actions {
			out = append(out, fmt.Sprintf("ar:repository-view:%s:%s:%s", format, repo, a))
		}
		return out

	case PrivilegeTypeRepositoryAdmin:
		format := defaultStar(p.Properties["format"])
		repo := defaultStar(p.Properties["repository"])
		actions := splitActions(p.Properties["actions"])
		out := make([]string, 0, len(actions))
		for _, a := range actions {
			out = append(out, fmt.Sprintf("ar:repository-admin:%s:%s:%s", format, repo, a))
		}
		return out

	case PrivilegeTypeRepositoryContentSelect:
		sel := defaultStar(p.Properties["contentSelector"])
		format := defaultStar(p.Properties["format"])
		repo := defaultStar(p.Properties["repository"])
		actions := splitActions(p.Properties["actions"])
		out := make([]string, 0, len(actions))
		for _, a := range actions {
			out = append(out, fmt.Sprintf("ar:repository-content-selector:%s:%s:%s:%s", sel, format, repo, a))
		}
		return out

	default:
		return nil
	}
}

func defaultStar(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "*"
	}
	return v
}

func splitActions(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []string{"*"}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{"*"}
	}
	return out
}

// MatchPermission проверяет, покрывает ли выданное право granted требуемое право required (в стиле Apache Shiro WildcardPermission).
// Пример: "ar:*" покрывает "ar:blobstores:create"; "ar:repository-view:apt:*:read" покрывает "ar:repository-view:apt:kali-proxy:read".
func MatchPermission(granted, required string) bool {
	if granted == "*" || granted == "ar:*" {
		return true
	}
	gParts := strings.Split(granted, ":")
	rParts := strings.Split(required, ":")

	for i := 0; i < len(rParts); i++ {
		if i >= len(gParts) {
			// Если granted короче required и заканчивается на "*", оно покрывает всё далее
			return len(gParts) > 0 && gParts[len(gParts)-1] == "*"
		}
		gSeg := gParts[i]
		rSeg := rParts[i]
		if gSeg == "*" {
			continue
		}
		if !segmentMatches(gSeg, rSeg) {
			return false
		}
	}

	// Если в granted остались сегменты сверх длины required, все они должны быть "*"
	for i := len(rParts); i < len(gParts); i++ {
		if gParts[i] != "*" {
			return false
		}
	}
	return true
}

func segmentMatches(gSeg, rSeg string) bool {
	if gSeg == rSeg {
		return true
	}
	// Поддержка списков через запятую в сегменте (например "browse,read")
	if strings.Contains(gSeg, ",") {
		for _, sub := range strings.Split(gSeg, ",") {
			if strings.TrimSpace(sub) == rSeg || strings.TrimSpace(sub) == "*" {
				return true
			}
		}
	}
	return false
}

// HasPermission проверяет наличие required хотя бы в одном паттерне из permissions.
func HasPermission(permissions []string, required string) bool {
	for _, p := range permissions {
		if MatchPermission(p, required) {
			return true
		}
	}
	return false
}

// FilterAnonymousReadOnlyPermissions оставляет для анонимного субъекта исключительно права
// на просмотр/чтение репозиториев (browse, read) и поиск (ar:search:read).
// Любые административные права, wildcard ar:* и права записи (add/edit/delete) отбрасываются.
func FilterAnonymousReadOnlyPermissions(permissions []string) []string {
	out := make([]string, 0, len(permissions))
	for _, perm := range permissions {
		if perm == "ar:search:read" {
			out = append(out, perm)
			continue
		}
		parts := strings.Split(perm, ":")
		if len(parts) == 5 && parts[0] == "ar" && parts[1] == "repository-view" {
			if parts[4] == "browse" || parts[4] == "read" {
				out = append(out, perm)
			}
			continue
		}
		if len(parts) == 6 && parts[0] == "ar" && parts[1] == "repository-content-selector" {
			if parts[5] == "browse" || parts[5] == "read" {
				out = append(out, perm)
			}
			continue
		}
	}
	return out
}

// FilterPermissionsByScopes ограничивает разрешения пользователя областями действия PAT-токена (scopes).
// Поддерживает wildcard ("*", "ar:*"), алиасы "read"/"write" и явные паттерны формата "ar:...".
func FilterPermissionsByScopes(userPerms, scopes []string) []string {
	if len(scopes) == 0 {
		return userPerms
	}
	var scopePatterns []string
	for _, raw := range scopes {
		sc := strings.TrimSpace(raw)
		if sc == "" {
			continue
		}
		switch strings.ToLower(sc) {
		case "*", "ar:*":
			return userPerms
		case "read":
			scopePatterns = append(scopePatterns,
				"ar:repository-view:*:*:browse",
				"ar:repository-view:*:*:read",
				"ar:repository-content-selector:*:*:*:browse",
				"ar:repository-content-selector:*:*:*:read",
				"ar:search:read",
			)
		case "write":
			scopePatterns = append(scopePatterns,
				"ar:repository-view:*:*:browse",
				"ar:repository-view:*:*:read",
				"ar:repository-view:*:*:add",
				"ar:repository-view:*:*:edit",
				"ar:repository-content-selector:*:*:*:browse",
				"ar:repository-content-selector:*:*:*:read",
				"ar:repository-content-selector:*:*:*:add",
				"ar:repository-content-selector:*:*:*:edit",
				"ar:search:read",
			)
		default:
			if strings.HasPrefix(sc, "ar:") {
				scopePatterns = append(scopePatterns, sc)
			}
		}
	}
	if len(scopePatterns) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, len(userPerms))
	var out []string
	add := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}

	for _, up := range userPerms {
		for _, sp := range scopePatterns {
			if MatchPermission(up, sp) {
				add(sp)
				continue
			}
			if MatchPermission(sp, up) {
				add(up)
				continue
			}
			if inter := intersectPermissionPatterns(up, sp); inter != "" {
				add(inter)
			}
		}
	}
	return out
}

func intersectPermissionPatterns(a, b string) string {
	ap := strings.Split(a, ":")
	bp := strings.Split(b, ":")
	if len(ap) != len(bp) {
		return ""
	}
	res := make([]string, len(ap))
	for i := range ap {
		seg := intersectSegment(ap[i], bp[i])
		if seg == "" {
			return ""
		}
		res[i] = seg
	}
	return strings.Join(res, ":")
}

func intersectSegment(a, b string) string {
	if a == "*" {
		return b
	}
	if b == "*" {
		return a
	}
	if a == b {
		return a
	}
	as := strings.Split(a, ",")
	bs := strings.Split(b, ",")
	bSet := make(map[string]bool, len(bs))
	for _, item := range bs {
		item = strings.TrimSpace(item)
		if item != "" {
			bSet[item] = true
		}
	}
	var out []string
	for _, item := range as {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if bSet["*"] || bSet[item] {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, ",")
}

// DetectRoleCycle проверяет, создаст ли добавление childNames в роль roleName цикл в графе ролей.
func DetectRoleCycle(roleName string, newChildren []string, graph map[string][]string) error {
	visited := make(map[string]bool)
	var walk func(curr string) error
	walk = func(curr string) error {
		if curr == roleName {
			return fmt.Errorf("обнаружена циклическая зависимость ролей с участием %q", roleName)
		}
		if visited[curr] {
			return nil
		}
		visited[curr] = true
		for _, next := range graph[curr] {
			if err := walk(next); err != nil {
				return err
			}
		}
		return nil
	}
	for _, ch := range newChildren {
		if err := walk(ch); err != nil {
			return err
		}
	}
	return nil
}
