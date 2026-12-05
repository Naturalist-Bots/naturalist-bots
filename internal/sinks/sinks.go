package sinks

import (
	"github.com/Naturalist-Bots/naturalist-bots/internal/sources"
)

type Sink interface {
	GetId() string
	GetSources() []sources.Source
	AddSource(sources.Source)
}
