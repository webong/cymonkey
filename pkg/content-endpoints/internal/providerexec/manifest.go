package providerexec

import (
	"path/filepath"

	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	"github.com/webong/ext/pkg/ext-go/engine/plugin/host/store"
	packagekit "github.com/webong/ext/pkg/ext-go/engine/plugin/package"
)

// LoadDescriptor reads the package descriptor beside the provider executable.
func LoadDescriptor(executable string) (plugin.Descriptor, error) {
	return packagekit.LoadDescriptor(filepath.Join(filepath.Dir(executable), store.ManifestName))
}
