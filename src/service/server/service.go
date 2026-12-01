package server

import (
	"sync"
	"time"
)

type Service struct {
	deployMu      sync.Mutex
	deployRunning map[string]bool
	deployPending map[string]bool
	restartFn     func(serviceName string) error
}

func NewService() *Service {
	return NewServiceWithRestartFn(func(serviceName string) error {
		return restartServiceWithTimeout(serviceName, 5*time.Minute)
	})
}

func NewServiceWithRestartFn(fn func(serviceName string) error) *Service {
	return &Service{
		deployRunning: make(map[string]bool),
		deployPending: make(map[string]bool),
		restartFn:     fn,
	}
}
