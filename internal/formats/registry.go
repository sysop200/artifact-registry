package formats

import (
	"artifact-registry/internal/formats/apt"
	"artifact-registry/internal/formats/helm"
	"artifact-registry/internal/formats/maven2"
	"artifact-registry/internal/formats/npm"
	"artifact-registry/internal/formats/nuget"
	"artifact-registry/internal/formats/oci"
	"artifact-registry/internal/formats/pypi"
	"artifact-registry/internal/formats/raw"
	"artifact-registry/internal/formats/rpm"
	"artifact-registry/internal/repository"
)

// NewDefaultRegistry регистрирует все 9 форматов: v1 (raw, apt, rpm, pypi, npm, oci) и v2 (maven2, helm, nuget).
func NewDefaultRegistry() *repository.PluginRegistry {
	reg := repository.NewPluginRegistry()
	reg.Register(raw.New())
	reg.Register(apt.New())
	reg.Register(rpm.New())
	reg.Register(pypi.New())
	reg.Register(npm.New())
	reg.Register(oci.New())
	reg.Register(maven2.New())
	reg.Register(helm.New())
	reg.Register(nuget.New())
	return reg
}
