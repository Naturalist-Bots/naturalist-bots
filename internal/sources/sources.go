package sources

// Source is a source of observations specific to a Sink. Sinks may have their own ignore rules for a source.
type Source interface {
	GetId() string
	GetSinkId() string
}
