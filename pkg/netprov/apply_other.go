//go:build !linux

package netprov

import (
	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

// ReconcileKernel calcula o plano de reconciliação (stub no-op fora de Linux para compilação/testes locais).
func ReconcileKernel(etcDir, machineIDPath string, logf func(string, ...any)) (DesiredState, error) {
	localSrv, err := servers.LoadLocalServer(etcDir+"/server.ini", machineIDPath, false, nil)
	if err != nil {
		return DesiredState{}, err
	}
	vls, _ := vlinks.LoadVLinksDir(etcDir+"/vlinks", false, nil)
	tuns, _ := tunnels.LoadTunnelsDir(etcDir+"/tunnels", false, nil)
	st := BuildDesiredState(localSrv, vls, tuns, nil)
	for _, msg := range st.NotImplemented {
		if logf != nil {
			logf("WARN %s", msg)
		}
	}
	return st, nil
}
