// Package pricing exposes the shared price list to local application code.
package pricing

import (
	"context"

	shared "github.com/baum-ai/baum/pricing"
)

type Family = shared.Family
type Model = shared.Model
type Rate = shared.Rate
type Source = shared.Source
type Speed = shared.Speed
type Usage = shared.Usage
type Document = shared.Document
type RateSet = shared.RateSet
type Tier = shared.Tier
type Entry = shared.Entry
type List = shared.List

const FamilyClaude = shared.FamilyClaude
const FamilyGPT = shared.FamilyGPT
const FamilyGemini = shared.FamilyGemini
const FamilyGrok = shared.FamilyGrok
const FamilyUnknown = shared.FamilyUnknown
const OriginEmbedded = shared.OriginEmbedded
const OriginFetched = shared.OriginFetched
const OriginCached = shared.OriginCached
const VendorClaudeCode = shared.VendorClaudeCode
const VendorCodex = shared.VendorCodex
const SpeedUnknown = shared.SpeedUnknown
const SpeedStandard = shared.SpeedStandard
const SpeedFast = shared.SpeedFast
const SpeedUltrafast = shared.SpeedUltrafast
const PublishedURL = shared.PublishedURL
const FormatVersion = shared.FormatVersion
const SourceLiteLLM = shared.SourceLiteLLM
const SourceManual = shared.SourceManual
const ReasonBilledByCursor = shared.ReasonBilledByCursor

func CurrentSource() Source                         { return shared.CurrentSource() }
func LoadPersisted(dir string) error                { return shared.LoadPersisted(dir) }
func Refresh(ctx context.Context, dir string) error { return shared.Refresh(ctx, dir) }
func UnpricedReason(model Model) string             { return shared.UnpricedReason(model) }
func ParseDocument(data []byte) (Document, error)   { return shared.ParseDocument(data) }
func NewList(document Document) *List               { return shared.NewList(document) }
func EmbeddedDocument() []byte                      { return shared.EmbeddedDocument() }
func Embedded() *List                               { return shared.Embedded() }
func Active() *List                                 { return shared.Active() }
func Install(list *List)                            { shared.Install(list) }
