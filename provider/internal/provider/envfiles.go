package provider

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/kairos-io/kairos/v4/provider/internal/services"
	loggerpkg "github.com/kairos-io/kairos/v4/sdk/types/logger"
	"github.com/kairos-io/kairos/v4/sdk/utils"
)

// secretEnvFiles lists every environment file the provider may have written on
// this node: the edgevpn one and, for each k3s and k0s service, the one of
// every init system.
func secretEnvFiles() []string {
	files := []string{EdgeVPNEnvFile}
	for _, name := range services.K3sServiceNames {
		for _, init := range services.K3sSpec(name).Init {
			files = append(files, init.EnvFile)
		}
	}
	for _, name := range services.K0sServiceNames {
		for _, init := range services.K0sSpec(name).Init {
			files = append(files, init.EnvFile)
		}
	}
	return files
}

// tightenEnvFiles makes the env files already on the node readable by root
// only.
//
// utils.WriteEnv does that for a file it writes, but a node that is already
// bootstrapped returns on the sentinel and never writes them again. Without
// this, a node installed by a release that wrote them 0644 keeps its join
// token readable by everyone across every upgrade.
//
// A failure is logged and not returned: the node worked with the old mode, and
// refusing to bootstrap would not protect the token either.
func tightenEnvFiles(logger loggerpkg.KairosLogger, rootDir string) {
	for _, file := range secretEnvFiles() {
		err := os.Chmod(filepath.Join(rootDir, file), utils.EnvFileMode)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			logger.Warnf("Could not restrict the mode of %s: %s", file, err.Error())
		}
	}
}
