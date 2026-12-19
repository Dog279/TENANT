package eval

import "embed"

//go:embed tasks/smoke/*.yaml tasks/fitness/*.yaml tasks/adversarial/*.yaml tasks/route/*.yaml tasks/vision/*.yaml tasks/ui/*.yaml tasks/tool-loop/*.yaml
var EmbeddedTasks embed.FS
