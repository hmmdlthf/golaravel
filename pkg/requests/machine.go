package requests

import "github.com/hmmdlthf/golaravel/pkg/support"

type move struct{ from, to State }

// baseMoves are allowed for every kind, with pricing on or off. The
// pending to pending move is an approval that advances to the next stage.
var baseMoves = map[move]bool{
	{StatePending, StatePending}:          true,
	{StatePending, StateWithDeveloper}:    true,
	{StatePending, StateRejected}:         true,
	{StatePending, StateMerged}:           true,
	{StateWithDeveloper, StateAccepted}:   true,
	{StateWithDeveloper, StateRejected}:   true,
	{StateWithDeveloper, StateDone}:       true,
	{StateWithDeveloper, StateMerged}:     true,
	{StateAccepted, StateDone}:            true,
	{StateAccepted, StateRejected}:        true,
	{StateAccepted, StateWithDeveloper}:   true,
	{StateAccepted, StateMerged}:          true,
	{StateWithDeveloper, StateInProgress}: true,
	{StateAccepted, StateInProgress}:      true,
	{StateInProgress, StateAccepted}:      true,
	{StateInProgress, StateWithDeveloper}: true,
	{StateInProgress, StateDone}:          true,
	{StateInProgress, StateRejected}:      true,
	{StateInProgress, StateMerged}:        true,
	{StateDone, StateWithDeveloper}:       true,
	{StateRejected, StateWithDeveloper}:   true,
}

// pricedMoves are allowed only for features while pricing is on.
var pricedMoves = map[move]bool{
	{StateWithDeveloper, StateQuoted}: true,
	{StateAccepted, StateQuoted}:      true,
	{StateInProgress, StateQuoted}:    true,
	{StateAgreed, StateInProgress}:    true,
	{StateQuoted, StateAgreed}:        true,
	{StateQuoted, StateRejected}:      true,
	{StateQuoted, StateDone}:          true,
	{StateQuoted, StateQuoted}:        true, // a new quote
	{StateQuoted, StateWithDeveloper}: true,
	{StateQuoted, StateAccepted}:      true,
	{StateAgreed, StateDone}:          true,
	{StateAgreed, StateRejected}:      true,
	{StateAgreed, StateWithDeveloper}: true,
}

// CanMove reports whether an item of the given kind may go from one state
// to another. The quoted and agreed states exist only for features while
// pricing is on.
func CanMove(kind string, from, to State, pricing bool) bool {
	m := move{from, to}
	if baseMoves[m] {
		return true
	}
	return pricing && kind == support.IntakeFeature && pricedMoves[m]
}
