package mirror

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"artifact-registry/internal/repository"
)

// ValidateFilters проверяет корректность regex-выражений в конфигурации зеркалирования.
func ValidateFilters(cfg *repository.MirroringConfig) error {
	if cfg == nil {
		return nil
	}
	if s := strings.TrimSpace(cfg.IncludeRegex); s != "" {
		if _, err := regexp.Compile(s); err != nil {
			return fmt.Errorf("%w: некорректный include_regex %q: %v", repository.ErrInvalidConfiguration, s, err)
		}
	}
	if s := strings.TrimSpace(cfg.ExcludeRegex); s != "" {
		if _, err := regexp.Compile(s); err != nil {
			return fmt.Errorf("%w: некорректный exclude_regex %q: %v", repository.ErrInvalidConfiguration, s, err)
		}
	}
	return nil
}

// FilterPackages применяет фильтры MirroringConfig (архитектуры, debuginfo, source, regex, keep_last_n_versions).
// Возвращает отфильтрованный список и количество отброшенных пакетов.
func FilterPackages(entries []PackageEntry, cfg *repository.MirroringConfig) ([]PackageEntry, int) {
	if cfg == nil {
		return entries, 0
	}

	archSet := make(map[string]struct{}, len(cfg.Architectures))
	for _, a := range cfg.Architectures {
		a = strings.ToLower(strings.TrimSpace(a))
		if a != "" {
			archSet[a] = struct{}{}
		}
	}

	var incRe, excRe *regexp.Regexp
	if s := strings.TrimSpace(cfg.IncludeRegex); s != "" {
		incRe, _ = regexp.Compile(s)
	}
	if s := strings.TrimSpace(cfg.ExcludeRegex); s != "" {
		excRe, _ = regexp.Compile(s)
	}

	filtered := make([]PackageEntry, 0, len(entries))
	for _, e := range entries {
		if len(archSet) > 0 {
			arch := strings.ToLower(strings.TrimSpace(e.Arch))
			if arch != "" {
				if _, ok := archSet[arch]; !ok {
					continue
				}
			}
		}
		if cfg.ExcludeSource && isSourcePackage(e) {
			continue
		}
		if cfg.ExcludeDebugInfo && isDebugPackage(e) {
			continue
		}
		if incRe != nil && !incRe.MatchString(e.Name) && !incRe.MatchString(e.Path) {
			continue
		}
		if excRe != nil && (excRe.MatchString(e.Name) || excRe.MatchString(e.Path)) {
			continue
		}
		filtered = append(filtered, e)
	}

	if cfg.KeepLastNVersions > 0 && len(filtered) > 0 {
		filtered = keepLastN(filtered, cfg.KeepLastNVersions)
	}

	return filtered, len(entries) - len(filtered)
}

func isSourcePackage(e PackageEntry) bool {
	arch := strings.ToLower(strings.TrimSpace(e.Arch))
	if arch == "src" || arch == "nosrc" || arch == "source" {
		return true
	}
	lp := strings.ToLower(e.Path)
	return strings.HasSuffix(lp, ".src.rpm") || strings.HasSuffix(lp, ".nosrc.rpm") || strings.HasSuffix(lp, ".dsc")
}

func isDebugPackage(e PackageEntry) bool {
	ln := strings.ToLower(e.Name)
	lp := strings.ToLower(e.Path)
	for _, marker := range []string{"-debuginfo", "-debugsource", "-dbgsym"} {
		if strings.Contains(ln, marker) || strings.Contains(lp, marker) {
			return true
		}
	}
	return strings.HasSuffix(ln, "-dbg")
}

func keepLastN(entries []PackageEntry, n int) []PackageEntry {
	type groupKey struct {
		name      string
		arch      string
		component string
	}
	groups := make(map[groupKey][]PackageEntry)
	order := make([]groupKey, 0)
	for _, e := range entries {
		k := groupKey{
			name:      strings.ToLower(e.Name),
			arch:      strings.ToLower(e.Arch),
			component: strings.ToLower(e.Component),
		}
		if _, exists := groups[k]; !exists {
			order = append(order, k)
		}
		groups[k] = append(groups[k], e)
	}

	out := make([]PackageEntry, 0, len(entries))
	for _, k := range order {
		list := groups[k]
		if len(list) <= n {
			out = append(out, list...)
			continue
		}
		sort.SliceStable(list, func(i, j int) bool {
			return compareVersions(list[i].Version, list[j].Version) > 0
		})
		out = append(out, list[:n]...)
	}
	return out
}

// compareVersions выполняет естественное сравнение версий пакетов (epoch:upstream-release).
// Возвращает >0 если a > b, <0 если a < b, 0 если равны.
func compareVersions(a, b string) int {
	aEpoch, aRest := splitEpoch(a)
	bEpoch, bRest := splitEpoch(b)
	if aEpoch != bEpoch {
		if aEpoch > bEpoch {
			return 1
		}
		return -1
	}
	aToks := tokenizeVersion(aRest)
	bToks := tokenizeVersion(bRest)
	maxLen := len(aToks)
	if len(bToks) > maxLen {
		maxLen = len(bToks)
	}
	for i := 0; i < maxLen; i++ {
		if i >= len(aToks) {
			return -1
		}
		if i >= len(bToks) {
			return 1
		}
		at, bt := aToks[i], bToks[i]
		if at == bt {
			continue
		}
		an, aErr := strconv.ParseInt(at, 10, 64)
		bn, bErr := strconv.ParseInt(bt, 10, 64)
		if aErr == nil && bErr == nil {
			if an > bn {
				return 1
			}
			if an < bn {
				return -1
			}
			continue
		}
		if at > bt {
			return 1
		}
		return -1
	}
	return 0
}

func splitEpoch(v string) (int, string) {
	if ep, rest, ok := strings.Cut(v, ":"); ok {
		if n, err := strconv.Atoi(ep); err == nil {
			return n, rest
		}
	}
	return 0, v
}

func tokenizeVersion(v string) []string {
	var toks []string
	var cur strings.Builder
	curDigit := false
	for i := 0; i < len(v); i++ {
		ch := v[i]
		isDigit := ch >= '0' && ch <= '9'
		isAlpha := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		if !isDigit && !isAlpha {
			if cur.Len() > 0 {
				toks = append(toks, cur.String())
				cur.Reset()
			}
			continue
		}
		if cur.Len() > 0 && curDigit != isDigit {
			toks = append(toks, cur.String())
			cur.Reset()
		}
		curDigit = isDigit
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		toks = append(toks, cur.String())
	}
	return toks
}
