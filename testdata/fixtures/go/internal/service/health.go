package service

import (
	"example.com/fixture/go/internal/store"
	"example.com/fixture/go/internal/util"
)

// HealthService coordinates liveness checks between callers and the store.
type HealthService struct {
	repo *store.Store
}

// NewHealthService wires a HealthService to its repository.
func NewHealthService(repo *store.Store) *HealthService {
	return &HealthService{repo: repo}
}

// Check returns the formatted liveness status.
func (s *HealthService) Check() string {
	record := s.repo.LoadHealth()
	return util.FormatStatus("health", record.Status)
}
