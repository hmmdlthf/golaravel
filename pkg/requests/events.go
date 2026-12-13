package requests

// ItemArrivedEvent is published when an item first waits at a stage.
type ItemArrivedEvent struct {
	Item  *Item
	Stage Stage
}

// ItemChangedEvent is published when an item changes state.
type ItemChangedEvent struct {
	Item     *Item
	From, To State
}

// ErrorEvent is published when the queue meets an error it cannot return.
// Op is one of "ingest", "job", "tracker", "provider", "store", "http".
type ErrorEvent struct {
	ItemID, Op string
	Err        error
}
