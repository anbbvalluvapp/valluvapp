package dmodelcore

import (
	"sync"
	"valluvapp/shared"
)

type TemporalityType = shared.TemporalityType

const (
	Date      = shared.Date
	DateTime  = shared.DateTime
	Timestamp = shared.Timestamp
)

type CaseSensitiveType = shared.CaseSensitiveType

const (
	CaseInsensitive = shared.CaseInsensitive
	CaseSensitive   = shared.CaseSensitive
	CaseNA          = shared.CaseNA
)


type Column = shared.Column

type RelationType = shared.RelationType

const (
	BelongsTo  = shared.BelongsTo  //Relation type to indicate the parent table in a one-to-many relationship
	HasMany    = shared.HasMany    //Relation type to indicate the child table in a one-to-many relationship
	ManyToMany = shared.ManyToMany //Relation type to indicate a many-to-many relationship
	LinkedTo   = shared.LinkedTo   //Relation type for polymorphic one-to-many linkage (e.g. attachments)
)

type Relation = shared.Relation

type Unique = shared.Unique

type ReadOnlyVirtualField = shared.ReadOnlyVirtualField

type Table = shared.Table

// Schema manages table mappings
type Schema struct {
	mu        sync.RWMutex
	tables    map[string]*Table
	Name      string
	ModelName string
}

// Dirty checking state tracker
type Tracker struct {
	snapshot map[string]any
}

// Scanner abstracts sql.Row and sql.Rows
type Scanner interface {
	Scan(dest ...any) error
}

type CollectionState int

const (
	Unchanged CollectionState = iota
	Added
	Modified
	Removed
)

type TrackedItem[T any] struct {
	Data  T
	State CollectionState
}
