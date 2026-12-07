// Package testsupport provides in-memory collaborators for boundary tests.
package testsupport

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

type txDriver struct{}
type conn struct{}
type tx struct{}

func (txDriver) Open(string) (driver.Conn, error) { return conn{}, nil }
func (conn) Prepare(string) (driver.Stmt, error)  { return nil, errors.New("unused") }
func (conn) Close() error                         { return nil }
func (conn) Begin() (driver.Tx, error)            { return tx{}, nil }
func (tx) Commit() error                          { return nil }
func (tx) Rollback() error                        { return nil }
func init()                                       { sql.Register("boundary-test", txDriver{}) }

type Fixture struct {
	ports.Repository
	db        *sql.DB
	Input     string
	Memory    *entities.Verbatim
	Candidate *entities.Candidate
	Embedding *entities.Embedding
}

func New() *Fixture         { db, _ := sql.Open("boundary-test", ""); return &Fixture{db: db} }
func (f *Fixture) Cleanup() { _ = f.db.Close() }
func (f *Fixture) Store() *interactors.StoreMemory {
	return interactors.NewStoreMemory(f, f, nil, &vector{fixture: f}, nil, nil)
}
func (f *Fixture) Begin() (*sql.Tx, error) { return f.db.Begin() }
func (f *Fixture) StoreVerbatimTx(_ context.Context, _ *sql.Tx, v *entities.Verbatim) error {
	f.Memory = v
	return nil
}
func (f *Fixture) StoreFingerprintTx(context.Context, *sql.Tx, *entities.Fingerprint) error {
	return nil
}
func (f *Fixture) StoreEmbeddingTx(_ context.Context, _ *sql.Tx, embedding *entities.Embedding) error {
	f.Embedding = embedding
	return nil
}
func (f *Fixture) StoreTags(context.Context, uuid.UUID, []string, string) error { return nil }
func (f *Fixture) AddNode(context.Context, *entities.CausalNode) error          { return nil }
func (f *Fixture) ExtractPipeline(_ context.Context, v *entities.Verbatim, _ *valueobjects.MemoryType) (*entities.Fingerprint, *entities.Embedding, error) {
	f.Input = v.Content
	return entities.NewFingerprint(v.ID, valueobjects.TypeFact, "test"), entities.NewEmbedding(v.ID, "test", []float32{1}), nil
}
func (f *Fixture) ModelHash() string { return "test" }

type vector struct {
	ports.VectorStore
	fixture *Fixture
}

func (v *vector) AddCandidate(_ context.Context, c *entities.Candidate) error {
	v.fixture.Candidate = c
	return nil
}

func (*Fixture) ClaimMemoryTx(context.Context, *sql.Tx, *entities.Verbatim, *entities.Fingerprint, ports.ClaimMode) (*ports.StoredMemory, error) {
	return nil, nil
}
