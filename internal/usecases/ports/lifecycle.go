package ports

import "errors"

// ErrConsolidationSourceChanged identifies a conditional restoration mismatch,
// as distinct from a database failure that must abort the transaction.
var ErrConsolidationSourceChanged = errors.New("consolidation source no longer belongs to synthesis")
