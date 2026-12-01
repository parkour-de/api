package server

import (
	"context"
	"log"
	"os/exec"
	"pkv/api/src/repository/t"
	"time"
)

// Hardcoded allowlist of deployable apps to their exact systemd Docker units.
var allowedDeployServices = map[string]string{
	"welldone": "docker-welldone.service",
}

// ResolveDeployService returns the hardcoded systemd unit for a known app.
func ResolveDeployService(app string) (string, bool) {
	svc, ok := allowedDeployServices[app]
	return svc, ok
}

// TriggerDeploy asynchronously restarts a hardcoded Docker systemd unit and
// coalesces overlapping triggers so concurrent webhooks never race systemctl.
func (s *Service) TriggerDeploy(app string) (string, bool, error) {
	serviceName, ok := allowedDeployServices[app]
	if !ok {
		return "", false, t.Errorf("unknown deploy target")
	}

	s.deployMu.Lock()
	if s.deployRunning == nil {
		s.deployRunning = make(map[string]bool)
	}
	if s.deployPending == nil {
		s.deployPending = make(map[string]bool)
	}
	if s.deployRunning[serviceName] {
		s.deployPending[serviceName] = true
		s.deployMu.Unlock()
		return serviceName, true, nil
	}
	s.deployRunning[serviceName] = true
	s.deployMu.Unlock()

	restart := s.restartFn
	if restart == nil {
		restart = func(name string) error {
			return restartServiceWithTimeout(name, 5*time.Minute)
		}
	}

	go func() {
		for {
			log.Printf("deploy: restarting %s", serviceName)
			if err := restart(serviceName); err != nil {
				log.Printf("deploy: failed to restart %s: %v", serviceName, err)
			} else {
				log.Printf("deploy: successfully restarted %s", serviceName)
			}

			s.deployMu.Lock()
			if s.deployPending[serviceName] {
				delete(s.deployPending, serviceName)
				s.deployMu.Unlock()
				continue
			}
			delete(s.deployRunning, serviceName)
			s.deployMu.Unlock()
			return
		}
	}()

	return serviceName, false, nil
}

func restartServiceWithTimeout(serviceName string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "/run/wrappers/bin/doas", "-u", "root", "/run/current-system/sw/bin/systemctl", "restart", serviceName)
	output, err := cmd.CombinedOutput()
	if err != nil {
		if len(output) > 0 {
			return t.Errorf("failed to restart %s: %w (%s)", serviceName, err, string(output))
		}
		return t.Errorf("failed to restart %s: %w", serviceName, err)
	}
	return nil
}
