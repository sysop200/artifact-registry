package formats

import (
	"artifact-registry/internal/formats/apt"
	"artifact-registry/internal/formats/npm"
	"artifact-registry/internal/formats/oci"
	"artifact-registry/internal/formats/pypi"
	"artifact-registry/internal/formats/raw"
	"artifact-registry/internal/formats/rpm"
	"artifact-registry/internal/repository"
)

// NewDefaultRegistry регистрирует все 6 приоритетных форматов версии v1: raw, apt, rpm, pypi, npm, oci.
func NewDefaultRegistry() *repository.PluginRegistry {
	reg := repository.NewPluginRegistry()
	reg.Register(raw.New())
	reg.Register(apt.New())
	reg.Register(rpm.New())
	reg.Register(pypi.New())
	reg.Register(npm.New())
	reg.Register(oci.New())
	return reg
}
