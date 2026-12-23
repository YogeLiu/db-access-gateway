package control

// Hard caps on what a resource or grant may allow.
const (
	MaxRows               = 1000
	MaxWriteRows          = 1000
	DefaultMaxWriteRows   = 100
	MinStatementTimeoutMS = 100
	MaxStatementTimeoutMS = 10000
)
