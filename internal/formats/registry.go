package formats

import (
	"artifact-registry/internal/formats/apt"
	"artifact-registry/internal/formats/raw"
	"artifact-registry/internal/formats/rpm"
	"artifact-registry/internal/repository"
)

// NewDefaultRegistry регистрирует все активные форматные плагины (Фаза 2: raw, apt, rpm).
func NewDefaultRegistry() *repository.PluginRegistry {
	reg := repository.NewPluginRegistry()
	reg.Register(raw.New())
	reg.Register(apt.New())
	reg.Register(rpm.New())
	return reg
}
