package proxmox

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/luthermonson/go-proxmox"
)

// deletingHost lists one machine, optionally fails its reads and records
// which machines were destroyed.
type deletingHost struct {
	vmid                  int
	failList, failMachine bool
	destroyed             []string
}

func newDeletingHost(t *testing.T, h *deletingHost) *ProxmoxClient {
	t.Helper()
	base := "/api2/json/nodes/" + lxcTestNode
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+base+"/status", func(w http.ResponseWriter, _ *http.Request) {
		writeCTData(w, refusedNode{Node: lxcTestNode})
	})
	mux.HandleFunc("GET "+base+"/qemu", func(w http.ResponseWriter, _ *http.Request) {
		if h.failList {
			writePVEError(w, "proxy handler failed")
			return
		}
		list := []refusedVMStatus{}
		if h.vmid != 0 {
			list = append(list, refusedVMStatus{h.vmid, refusedVMName, VirtualMachineStoppedState})
		}
		writeCTData(w, list)
	})
	mux.HandleFunc("GET "+base+"/qemu/{vmid}/status/current", func(w http.ResponseWriter, _ *http.Request) {
		if h.failMachine {
			writePVEError(w, "got timeout")
			return
		}
		writeCTData(w, refusedVMStatus{h.vmid, refusedVMName, VirtualMachineStoppedState})
	})
	mux.HandleFunc("GET "+base+"/qemu/{vmid}/config", func(w http.ResponseWriter, _ *http.Request) {
		writeCTData(w, map[string]any{virtualMachineCPUOption: 1})
	})
	mux.HandleFunc("DELETE "+base+"/qemu/{vmid}", func(w http.ResponseWriter, r *http.Request) {
		h.destroyed = append(h.destroyed, r.PathValue("vmid"))
		writeCTData(w, fakeCTUPID("qmdestroy", h.vmid))
	})
	mux.HandleFunc("GET "+base+"/tasks/", func(w http.ResponseWriter, _ *http.Request) {
		writeCTData(w, refusingTask{VirtualMachineStoppedState, "OK"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := proxmox.NewClient(srv.URL+"/api2/json",
		proxmox.WithAPIToken("test@pve!t", "secret"),
		proxmox.WithHTTPClient(srv.Client()))
	return &ProxmoxClient{Client: client, nodesCache: make(map[string]NodeCache)}
}

// The controller drops the finalizer on NotFoundError, so a failed lookup must
// never look like one: the machine would stay in Proxmox with no record of it.
func TestDeleteVMReportsNotFoundOnlyForAnAbsentMachine(t *testing.T) {
	for name, tc := range map[string]struct {
		host   deletingHost
		absent bool
	}{
		"list fails":           {deletingHost{vmid: refusedVMID, failList: true}, false},
		"machine unreadable":   {deletingHost{vmid: refusedVMID, failMachine: true}, false},
		"machine is not there": {deletingHost{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			err := newDeletingHost(t, &tc.host).DeleteVM(refusedVMName, lxcTestNode)
			var notFound *NotFoundError
			if err == nil || errors.As(err, &notFound) != tc.absent {
				t.Fatalf("err = %v, want an error with not found = %t", err, tc.absent)
			}
			if len(tc.host.destroyed) != 0 {
				t.Fatalf("destroyed %v", tc.host.destroyed)
			}
		})
	}
}

// A cached VMID may belong to another machine by now, or to none.
func TestDeleteVMIgnoresAStaleVMID(t *testing.T) {
	h := &deletingHost{vmid: refusedVMID}
	pc := newDeletingHost(t, h)
	if _, err := pc.getVirtualMachine(refusedVMName, lxcTestNode); err != nil {
		t.Fatal(err)
	}
	h.vmid = refusedVMID + 1
	if err := pc.DeleteVM(refusedVMName, lxcTestNode); err != nil {
		t.Fatal(err)
	}
	if len(h.destroyed) != 1 || h.destroyed[0] != "101" {
		t.Fatalf("destroyed %v, want only the machine that has the name now", h.destroyed)
	}
	h.vmid = 0
	var notFound *NotFoundError
	if err := pc.DeleteVM(refusedVMName, lxcTestNode); !errors.As(err, &notFound) {
		t.Fatalf("err = %v, want not found once the machine is gone", err)
	}
}
