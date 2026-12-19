package pgkit

// InsertOption configures optional per-call behavior for Insert.
type InsertOption interface {
	applyInsert(*insertConfig)
}

// UpsertOption configures optional per-call behavior for Upsert.
type UpsertOption interface {
	applyUpsert(*upsertConfig)
}

// UpdateOption configures optional per-call behavior for Update.
type UpdateOption interface {
	applyUpdate(*updateConfig)
}

// DeleteOption configures optional per-call behavior for Delete.
type DeleteOption interface {
	applyDelete(*deleteConfig)
}

type insertConfig struct {
	dest any
}

type upsertConfig struct {
	dest   any
	status *WriteStatus
}

type updateConfig struct {
	dest any
}

type deleteConfig struct {
	dest any
}

type returningOpt struct {
	dest any
}

func (r returningOpt) applyInsert(c *insertConfig) { c.dest = r.dest }
func (r returningOpt) applyUpsert(c *upsertConfig) { c.dest = r.dest }
func (r returningOpt) applyUpdate(c *updateConfig) { c.dest = r.dest }
func (r returningOpt) applyDelete(c *deleteConfig) { c.dest = r.dest }

// Returning scans all rows returned by a write query (Insert, Upsert, Update, Delete)
// into dest. Pair with the query's Returning field to restrict columns, or omit it
// to return all columns.
func Returning[T any](dest *[]T) returningOpt {
	return returningOpt{dest: dest}
}

// WriteStatus holds the outcome of a write call (such as Upsert) when passed via the Status option.
type WriteStatus struct {
	ID      string
	Created bool // true if a new record was inserted; false if an existing record was updated or skipped
}

type statusOpt struct {
	status *WriteStatus
}

func (s statusOpt) applyUpsert(c *upsertConfig) { c.status = s.status }

// Status populates status with the write outcome (ID and whether the row was inserted).
func Status(status *WriteStatus) statusOpt {
	return statusOpt{status: status}
}
