package formats

import "artifact-registry/internal/repository"

// Plugin — публичный псевдоним единого интерфейса форматного плагина (v1 и v2).
type Plugin = repository.FormatPlugin

// Registry — реестр зарегистрированных плагинов форматов.
type Registry = repository.PluginRegistry
