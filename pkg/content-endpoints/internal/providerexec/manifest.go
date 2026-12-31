package providerexec

import (
	"path/filepath"

	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	packagekit "github.com/webong/ext/pkg/ext-go/engine/plugin/package"
)

// LoadDescriptor reads the package descriptor beside the provider executable.
func LoadDescriptor(executable string) (plugin.Descriptor, error) {
	return packagekit.LoadDescriptor(filepath.Join(filepath.Dir(executable), store.ManifestName))
}
