package litebackup

import (
	"context"
	"iter"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
)

// Events reads the daemon's event log: Client.Events.
type Events struct {
	client *Client
}

// EventPageArgs selects a page of events. Nil reads the oldest events.
type EventPageArgs struct {
	// After returns events with IDs greater than this one; -1 returns no
	// events, and a NextCursor at the end of the log, for reading on from
	// now. Nil reads from the oldest. Not with Cursor, even when 0.
	After *int64
	// Cursor reads the page after the one that returned it as NextCursor,
	// instead of After. It is opaque; empty is no cursor.
	Cursor string
	// Wait waits up to this long for the first new event.
	Wait time.Duration
	// Limit returns at most this many events; the daemon's page size when 0.
	Limit int
}

// Page returns one page of events, oldest first, waiting up to Wait for the
// first new one. Watch follows them.
func (e *Events) Page(ctx context.Context, args *EventPageArgs) (*Page[Event], error) {
	list, err := e.client.eventList(ctx, args)
	if err != nil {
		return nil, err
	}
	// The daemon follows events by ID: the next page starts after the
	// position this one read up to, which a page without events has too.
	cursor := strconv.FormatInt(list.NextEventID, 10)
	return &Page[Event]{Items: eventValues(list.Events), NextCursor: &cursor}, nil
}

// eventList reads one page of events as the wire has it, with the ID the
// next read continues after.
func (c *Client) eventList(ctx context.Context, args *EventPageArgs) (*protocol.EventList, error) {
	if args == nil {
		args = &EventPageArgs{}
	}
	if args.Wait < 0 {
		return nil, invalidArgument("the event wait must not be negative")
	}
	waitMillis := roundedMillis(args.Wait)
	if args.Limit < 0 {
		return nil, invalidArgument("the event limit must not be negative")
	}
	if args.After != nil && args.Cursor != "" {
		return nil, invalidArgument("pass after or cursor, not both")
	}
	var after int64
	if args.After != nil {
		after = *args.After
	}
	if args.Cursor != "" {
		parsed, err := eventCursor(args.Cursor)
		if err != nil {
			return nil, err
		}
		after = parsed
	}
	query := url.Values{}
	// A cursor is sent exactly as given, "0" included; an After of 0 is the
	// daemon's default and is left out.
	if after != 0 || args.Cursor != "" {
		query.Set("after_event_id", strconv.FormatInt(after, 10))
	}
	if waitMillis > 0 {
		query.Set("wait_millis", strconv.FormatInt(waitMillis, 10))
	}
	if args.Limit > 0 {
		query.Set("limit", strconv.Itoa(args.Limit))
	}
	path := "/v1/events/list"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var answer eventListAnswer
	if err := c.call(ctx, &callArgs{
		method:        http.MethodGet,
		path:          path,
		answer:        &answer,
		serverTimeout: args.Wait,
	}); err != nil {
		return nil, err
	}
	// Read as 0, a missing position would follow the log again from its
	// oldest event.
	if answer.NextEventID == nil {
		return nil, &Error{
			Code:    CodeInvalidResponse,
			Message: "the daemon answered an event page without next_event_id",
			Status:  http.StatusOK,
		}
	}
	return &protocol.EventList{Events: answer.Events, NextEventID: *answer.NextEventID}, nil
}

// eventListAnswer is an event page as decoded, with next_event_id nullable
// so that an answer without it, which the spec requires, can be refused.
type eventListAnswer struct {
	Events      []protocol.Event `json:"events"`
	NextEventID *int64           `json:"next_event_id"`
}

// eventCursor returns the event ID an event page's cursor names: the
// decimal digits of an integer from 0 to 2^63-1, with no sign or leading
// zero. Anything else is invalid_argument.
func eventCursor(cursor string) (int64, error) {
	canonical := cursor == "0" || cursor[0] != '0'
	for _, digit := range []byte(cursor) {
		canonical = canonical && digit >= '0' && digit <= '9'
	}
	parsed, err := strconv.ParseInt(cursor, 10, 64)
	if !canonical || err != nil {
		return 0, invalidArgument("the cursor is not one an event page returned")
	}
	return parsed, nil
}

// WatchEventsArgs selects where a watch starts and which events it yields.
type WatchEventsArgs struct {
	// After starts with events after this ID; -1 starts at the end of the
	// log, for events from now on; 0 starts at the oldest.
	After int64
	// Types yields only events of these types; every type when nil. An
	// empty non-nil Types is invalid_argument.
	Types []EventType
	// Name yields only events about this database; every database when empty.
	Name string
	// Wait is how long each long-poll waits for a new event; 30s when 0.
	Wait time.Duration
	// OnError is called with each failed long-poll before it is retried.
	OnError func(err error)
}

const (
	// firstRetryDelay and maximumRetryDelay bound the backoff between failed long-polls.
	firstRetryDelay   = 250 * time.Millisecond
	maximumRetryDelay = 10 * time.Second
	// defaultEventWait is how long one events long-poll waits by default.
	defaultEventWait = 30 * time.Second
)

// Watch yields events, oldest first, by long-polling the daemon until the
// caller stops or ctx ends. Types and Name filter what it yields; the cursor
// still moves past the events they skip. A failed long-poll is retried with
// backoff from the same cursor; cancellation, a closed client,
// sdk_unsupported, daemon_unsupported, invalid_argument, and cursor_expired
// (the cursor is older than the oldest event kept; choose a new one) are
// yielded as the last error.
func (e *Events) Watch(ctx context.Context, args *WatchEventsArgs) iter.Seq2[Event, error] {
	if args == nil {
		args = &WatchEventsArgs{}
	}
	settings := *args
	settings.Types = slices.Clone(args.Types)
	if settings.Wait == 0 {
		settings.Wait = defaultEventWait
	}
	return func(yield func(Event, error) bool) {
		if settings.Types != nil && len(settings.Types) == 0 {
			yield(Event{}, invalidArgument(
				"types needs at least one event type, or nil for every type",
			))
			return
		}
		cursor := settings.After
		delay := firstRetryDelay
		for {
			page, err := e.client.eventList(
				ctx,
				&EventPageArgs{After: new(cursor), Wait: settings.Wait},
			)
			if err != nil {
				if ctx.Err() != nil || watchEnds(err) {
					yield(Event{}, err)
					return
				}
				if settings.OnError != nil {
					settings.OnError(err)
				}
				select {
				case <-ctx.Done():
					yield(
						Event{},
						&Error{
							Code:    CodeCancelled,
							Message: "the watch was cancelled",
							Err:     ctx.Err(),
						},
					)
					return
				case <-time.After(delay):
				}
				delay = min(delay*2, maximumRetryDelay)
				continue
			}
			delay = firstRetryDelay
			for index := range page.Events {
				event := eventValue(&page.Events[index])
				cursor = max(cursor, event.ID)
				if !settings.matches(&event) {
					continue
				}
				if !yield(event, nil) {
					return
				}
			}
			cursor = max(cursor, page.NextEventID)
		}
	}
}

// matches reports whether a watch yields event.
func (a *WatchEventsArgs) matches(event *Event) bool {
	if a.Types != nil && !slices.Contains(a.Types, event.Type) {
		return false
	}
	return a.Name == "" || event.Name != nil && *event.Name == a.Name
}

// watchEnds reports an error a retry cannot fix, which ends a watch.
func watchEnds(err error) bool {
	for _, code := range []ErrorCode{
		CodeCancelled,
		CodeClosed,
		CodeSDKUnsupported,
		CodeDaemonUnsupported,
		CodeInvalidArgument,
		CodeCursorExpired,
	} {
		if IsCode(err, code) {
			return true
		}
	}
	return false
}
