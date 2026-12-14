package assistant

import (
	"fmt"

	gopsutilnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
)

// portHolder is one TCP port a process is listening on.
type portHolder struct {
	Port    int
	PID     int
	Process string
}

// listeningPorts is the seam a test replaces, so port ownership can be tested
// without depending on which other processes this machine happens to run.
var listeningPorts = scanListeningPorts

// scanListeningPorts lists the machine's listening TCP ports with their owners.
// A pid of zero is skipped: the platform could not attribute the socket.
func scanListeningPorts() ([]portHolder, error) {
	connections, err := gopsutilnet.Connections("tcp")
	if err != nil {
		return nil, fmt.Errorf("list listening ports: %w", err)
	}

	names := map[int32]string{}
	listeners := make([]portHolder, 0, len(connections))
	for _, connection := range connections {
		if connection.Status != "LISTEN" || connection.Laddr.Port == 0 || connection.Pid <= 0 {
			continue
		}
		name, seen := names[connection.Pid]
		if !seen {
			if owner, err := process.NewProcess(connection.Pid); err == nil {
				if value, err := owner.Name(); err == nil {
					name = value
				}
			}
			names[connection.Pid] = name
		}
		listeners = append(listeners, portHolder{
			Port:    int(connection.Laddr.Port),
			PID:     int(connection.Pid),
			Process: name,
		})
	}
	return listeners, nil
}

// holderOn returns the process holding port, if one is listening.
func holderOn(port int, listeners []portHolder) (portHolder, bool) {
	for _, entry := range listeners {
		if entry.Port == port {
			return entry, true
		}
	}
	return portHolder{}, false
}
