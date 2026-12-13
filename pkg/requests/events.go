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

// PriceOfferedEvent is published, after the commit, each time a requester is
// offered a price: once per requester and walk. The app uses it to show the
// requester the offer and to answer it with POST {prefix}/mine/{id}/accept or
// /decline, where id is Item.ID. Amount is in minor units.
type PriceOfferedEvent struct {
	Item               *Item
	SourceID, TicketID string
	Amount             int64
	Currency           string
}

// ErrorEvent is published when the queue meets an error it cannot return.
// Op is one of "ingest", "job", "tracker", "provider", "store", "http".
type ErrorEvent struct {
	ItemID, Op string
	Err        error
}
