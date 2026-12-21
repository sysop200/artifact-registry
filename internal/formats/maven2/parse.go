package maven2

import (
	"encoding/xml"
	"fmt"
	"path"
	"regexp"
	"strings"
)

var (
	// Пример timestamped snapshot: 1.0.0-20261221.112233-5
	snapshotTimestampRe = regexp.MustCompile(`^(.+)-(\d{8}\.\d{6})-(\d+)$`)
	checksumExts        = []string{".md5", ".sha1", ".sha256", ".sha512"}
)

// GAVCoords описывает разобранные координаты пути Maven 2.
type GAVCoords struct {
	GroupID       string
	ArtifactID    string
	Version       string // может быть base version (1.0.0-SNAPSHOT) или release (1.0.0)
	FullVersion   string // фактическая версия файла (может быть timestamped 1.0.0-20261221.112233-5)
	Classifier    string
	Extension     string // конечное расширение (без .md5/.sha1/.sha256/.sha512)
	ChecksumExt   string // "", "md5", "sha1", "sha256", "sha512"
	Filename      string // имя базового файла (без checksum-расширения)
	IsSnapshot    bool
	IsTimestamped bool
	Timestamp     string
	BuildNumber   string
	IsMetadata    bool
	IsArchetype   bool
}

// ParseMavenPath разбирает стандартный путь Maven 2:
//   - archetype-catalog.xml(.md5|.sha1|...)
//   - <group/path>/<artifactId>/maven-metadata.xml(.md5|...)
//   - <group/path>/<artifactId>/<version>/maven-metadata.xml(.md5|...)
//   - <group/path>/<artifactId>/<version>/<artifactId>-<version>[-<classifier>].<ext>(.md5|...)
func ParseMavenPath(rawPath string) (*GAVCoords, error) {
	clean := strings.Trim(strings.TrimSpace(rawPath), "/")
	if clean == "" {
		return nil, fmt.Errorf("пустой путь Maven")
	}

	c := &GAVCoords{}
	work := clean
	for _, ext := range checksumExts {
		if strings.HasSuffix(strings.ToLower(work), ext) {
			c.ChecksumExt = strings.TrimPrefix(ext, ".")
			work = work[:len(work)-len(ext)]
			break
		}
	}

	base := path.Base(work)
	c.Filename = base
	if work == "archetype-catalog.xml" {
		c.IsMetadata = true
		c.IsArchetype = true
		c.Extension = "xml"
		return c, nil
	}

	parts := strings.Split(work, "/")
	if base == "maven-metadata.xml" {
		c.IsMetadata = true
		c.Extension = "xml"
		if len(parts) < 3 {
			return nil, fmt.Errorf("некорректный путь maven-metadata.xml: %q", rawPath)
		}
		// Проверяем, это версия-уровень (.../<artifactId>/<version>/maven-metadata.xml)
		// или артефакт-уровень (.../<artifactId>/maven-metadata.xml)
		maybeVer := parts[len(parts)-2]
		if len(parts) >= 4 && strings.HasSuffix(maybeVer, "-SNAPSHOT") {
			c.Version = maybeVer
			c.FullVersion = maybeVer
			c.ArtifactID = parts[len(parts)-3]
			c.GroupID = strings.Join(parts[:len(parts)-3], ".")
			c.IsSnapshot = true
		} else {
			c.ArtifactID = parts[len(parts)-2]
			c.GroupID = strings.Join(parts[:len(parts)-2], ".")
		}
		return c, nil
	}

	if len(parts) < 4 {
		return nil, fmt.Errorf("некорректный путь GAV Maven 2: %q", rawPath)
	}

	c.Version = parts[len(parts)-2]
	c.ArtifactID = parts[len(parts)-3]
	c.GroupID = strings.Join(parts[:len(parts)-3], ".")
	c.IsSnapshot = strings.HasSuffix(c.Version, "-SNAPSHOT")

	if c.GroupID == "" || c.ArtifactID == "" || c.Version == "" {
		return nil, fmt.Errorf("неполные координаты GAV в пути %q", rawPath)
	}

	// Разбор имени файла: <artifactId>-<fullVersion>[-<classifier>].<ext>
	prefix := c.ArtifactID + "-"
	if !strings.HasPrefix(base, prefix) {
		return nil, fmt.Errorf("имя файла %q не начинается с %q", base, prefix)
	}
	rest := strings.TrimPrefix(base, prefix)

	// Определяем базовую версию для snapshot (1.0.0-SNAPSHOT -> 1.0.0)
	baseVer := c.Version
	if c.IsSnapshot {
		snapBase := strings.TrimSuffix(c.Version, "-SNAPSHOT")
		if strings.HasPrefix(rest, snapBase+"-") {
			// Может быть timestamped: 1.0.0-20261221.112233-5[-classifier].ext
			tail := strings.TrimPrefix(rest, snapBase+"-")
			if len(tail) >= 17 {
				// Ищем шаблон YYYYMMDD.HHMMSS-<num>
				idx := strings.IndexByte(tail, '-')
				if idx == 15 {
					tsPart := tail[:15]
					afterTS := tail[16:]
					// Build number до первой '.' или '-'
					sepIdx := strings.IndexAny(afterTS, ".-")
					var buildNum, afterBuild string
					if sepIdx > 0 {
						buildNum = afterTS[:sepIdx]
						afterBuild = afterTS[sepIdx:]
					}
					fullCandidate := snapBase + "-" + tsPart + "-" + buildNum
					if snapshotTimestampRe.MatchString(fullCandidate) {
						c.FullVersion = fullCandidate
						c.Timestamp = tsPart
						c.BuildNumber = buildNum
						c.IsTimestamped = true
						c.Classifier, c.Extension = splitClassifierExt(afterBuild)
						return c, nil
					}
				}
			}
		}
	}

	if !strings.HasPrefix(rest, baseVer) {
		return nil, fmt.Errorf("версия файла %q не соответствует каталогу %q", base, c.Version)
	}
	c.FullVersion = baseVer
	suffix := strings.TrimPrefix(rest, baseVer)
	c.Classifier, c.Extension = splitClassifierExt(suffix)
	if c.Extension == "" {
		return nil, fmt.Errorf("не удалось определить расширение артефакта в %q", base)
	}
	return c, nil
}

// splitClassifierExt разбирает хвост после версии: ".jar", ".tar.gz", "-sources.jar", "-jdk17.jar".
func splitClassifierExt(suffix string) (classifier, ext string) {
	if suffix == "" {
		return "", ""
	}
	if strings.HasPrefix(suffix, "-") {
		trimmed := suffix[1:]
		dot := strings.IndexByte(trimmed, '.')
		if dot > 0 {
			return trimmed[:dot], trimmed[dot+1:]
		}
		return "", trimmed
	}
	if strings.HasPrefix(suffix, ".") {
		return "", suffix[1:]
	}
	return "", suffix
}

// BaseArtifactPath строит канонический путь артефакта Maven 2.
func BaseArtifactPath(groupID, artifactID, version, classifier, ext string) string {
	groupPath := strings.ReplaceAll(strings.TrimSpace(groupID), ".", "/")
	ext = strings.TrimPrefix(strings.TrimSpace(ext), ".")
	fname := fmt.Sprintf("%s-%s", artifactID, version)
	if classifier != "" {
		fname += "-" + classifier
	}
	fname += "." + ext
	return fmt.Sprintf("%s/%s/%s/%s", groupPath, artifactID, version, fname)
}

// POMProject описывает основные поля Maven pom.xml.
type POMProject struct {
	XMLName     xml.Name  `xml:"project"`
	GroupID     string    `xml:"groupId"`
	ArtifactID  string    `xml:"artifactId"`
	Version     string    `xml:"version"`
	Packaging   string    `xml:"packaging"`
	Name        string    `xml:"name"`
	Description string    `xml:"description"`
	Parent      POMParent `xml:"parent"`
}

// POMParent хранит координаты родительского POM для наследования groupId/version.
type POMParent struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
}

// ParsePOM разбирает pom.xml и применяет наследование groupId/version из <parent>.
func ParsePOM(data []byte) (*POMProject, error) {
	var p POMProject
	if err := xml.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("ошибка разбора pom.xml: %w", err)
	}
	p.GroupID = strings.TrimSpace(p.GroupID)
	p.ArtifactID = strings.TrimSpace(p.ArtifactID)
	p.Version = strings.TrimSpace(p.Version)
	p.Packaging = strings.TrimSpace(p.Packaging)
	if p.GroupID == "" {
		p.GroupID = strings.TrimSpace(p.Parent.GroupID)
	}
	if p.Version == "" {
		p.Version = strings.TrimSpace(p.Parent.Version)
	}
	if p.Packaging == "" {
		p.Packaging = "jar"
	}
	return &p, nil
}
