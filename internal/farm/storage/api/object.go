package api

import "encoding/json"

// ObjectKey identifies a row to Reader.Get.
type ObjectKey string

func ObjectKeyFromObject(obj Object) ObjectKey { return ObjectKey(obj.GetID()) }

// Object is implemented by every type Storage can persist. Kind also
// selects which table a Postgres-backed Storage reads/writes.
type Object interface {
	Kind() string
	GetID() string
	DeepCopy() Object
	GetStateVersion() int64
	SetStateVersion(v int64)
}

// Row is one stored row as Reader.List reads it back: StateVersion
// comes from storage's own column, not from anything embedded in Data.
type Row struct {
	Data         json.RawMessage
	StateVersion int64
}

// ObjectList is populated in place by Reader.List: callers pass a pointer
// to a concrete type (e.g. *typ.NodeList), which unmarshals the matching
// rows into its own Items field.
type ObjectList interface {
	Kind() string
	UnmarshalItems(rows []Row) error
}
