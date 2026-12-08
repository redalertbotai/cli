package store

// HealthRecord is the liveness state returned by the repository.
type HealthRecord struct {
	Status string
}

// Store is a static repository used by the health fixture.
type Store struct{}

// NewStore returns an empty Store.
func NewStore() *Store {
	return &Store{}
}

// LoadHealth returns the stored liveness record.
func (s *Store) LoadHealth() HealthRecord {
	return HealthRecord{Status: "ok"}
}
