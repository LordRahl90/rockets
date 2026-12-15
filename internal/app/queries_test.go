package app_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"rockets/internal/app"
	"rockets/internal/domain/rocket"
)

const channelC rocket.Channel = "0e9e9df5-38fd-52e2-916f-c858b9eb4ea5"

type fakeReader struct {
	snapshots map[rocket.Channel]rocket.Snapshot
	list      []rocket.Snapshot
	messages  []app.MessageRecord
	gotPage   app.Page
	err       error
	gotOpts   app.ListOptions
}

func (r *fakeReader) Messages(_ context.Context, _ rocket.Channel, page app.Page) (app.MessagePage, error) {
	r.gotPage = page
	return app.MessagePage{Records: r.messages, Page: page, TotalRecords: int64(len(r.messages))}, nil
}

func (r *fakeReader) Get(_ context.Context, channel rocket.Channel) (rocket.Snapshot, error) {
	if r.err != nil {
		return rocket.Snapshot{}, r.err
	}
	s, ok := r.snapshots[channel]
	if !ok {
		return rocket.Snapshot{}, app.ErrNotFound
	}
	return s, nil
}

func (r *fakeReader) List(_ context.Context, opts app.ListOptions) ([]rocket.Snapshot, error) {
	r.gotOpts = opts
	if r.err != nil {
		return nil, r.err
	}
	return r.list, nil
}

func snapshot(channel rocket.Channel, status rocket.Status) rocket.Snapshot {
	return rocket.Snapshot{Channel: channel, Status: status, Type: "Thor-Agena", Mission: "SKYLAB", Speed: 500}
}

func TestQueriesGet(t *testing.T) {
	reader := &fakeReader{snapshots: map[rocket.Channel]rocket.Snapshot{
		channelA: snapshot(channelA, rocket.StatusInFlight),
		channelB: snapshot(channelB, rocket.StatusAwaitingLaunch),
		channelC: snapshot(channelC, rocket.StatusExploded),
	}}
	queries := app.NewQueries(reader)

	tests := []struct {
		name    string
		channel rocket.Channel
		wantErr error
	}{
		{"in flight is visible", channelA, nil},
		{"exploded is visible", channelC, nil},
		{"awaiting launch is hidden", channelB, app.ErrNotFound},
		{"unknown is not found", "00000000-0000-0000-0000-000000000000", app.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := queries.Get(t.Context(), tt.channel)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && got.Channel != tt.channel {
				t.Errorf("channel = %q, want %q", got.Channel, tt.channel)
			}
			if tt.wantErr != nil && got.Channel != "" {
				t.Errorf("snapshot = %+v, want zero value", got)
			}
		})
	}
}

func TestQueriesGetPassesThroughErrors(t *testing.T) {
	readerErr := errors.New("database down")

	_, err := app.NewQueries(&fakeReader{err: readerErr}).Get(t.Context(), channelA)
	if !errors.Is(err, readerErr) {
		t.Fatalf("err = %v, want %v", err, readerErr)
	}
}

func TestQueriesMessages(t *testing.T) {
	records := []app.MessageRecord{{State: app.MessageApplied}}
	reader := &fakeReader{
		snapshots: map[rocket.Channel]rocket.Snapshot{
			channelA: snapshot(channelA, rocket.StatusInFlight),
			channelB: snapshot(channelB, rocket.StatusAwaitingLaunch),
		},
		messages: records,
	}
	queries := app.NewQueries(reader)

	page := app.Page{Number: 2, Size: 10}
	got, err := queries.Messages(t.Context(), channelA, page)
	if err != nil || len(got.Records) != 1 {
		t.Fatalf("Messages(launched) = %v, %v; want 1 record", got, err)
	}
	if reader.gotPage != page {
		t.Errorf("reader got page %+v, want %+v", reader.gotPage, page)
	}
	for _, ch := range []rocket.Channel{channelB, channelC} {
		if _, err := queries.Messages(t.Context(), ch, page); !errors.Is(err, app.ErrNotFound) {
			t.Errorf("Messages(%s) err = %v, want ErrNotFound", ch, err)
		}
	}
	for _, bad := range []app.Page{{}, {Number: 1}, {Number: 1, Size: app.MaxPageSize + 1}} {
		if _, err := queries.Messages(t.Context(), channelA, bad); !errors.Is(err, app.ErrInvalidPage) {
			t.Errorf("Messages(page %+v) err = %v, want ErrInvalidPage", bad, err)
		}
	}
}

func TestParsePage(t *testing.T) {
	tests := []struct {
		name, number, size string
		want               app.Page
		wantErr            bool
	}{
		{"defaults", "", "", app.Page{Number: 1, Size: 100}, false},
		{"explicit", "3", "25", app.Page{Number: 3, Size: 25}, false},
		{"max size", "1", "100", app.Page{Number: 1, Size: 100}, false},
		{"size over max", "1", "101", app.Page{}, true},
		{"zero page", "0", "", app.Page{}, true},
		{"zero size", "", "0", app.Page{}, true},
		{"negative page", "-1", "", app.Page{}, true},
		{"not a number", "two", "", app.Page{}, true},
		{"fraction", "", "10.5", app.Page{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := app.ParsePage(tt.number, tt.size)
			if tt.wantErr {
				if !errors.Is(err, app.ErrInvalidPage) {
					t.Fatalf("err = %v, want ErrInvalidPage", err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("ParsePage(%q, %q) = %+v, %v; want %+v", tt.number, tt.size, got, err, tt.want)
			}
		})
	}
}

func TestMessagePageTotalPages(t *testing.T) {
	tests := []struct {
		total, size, want int64
	}{
		{0, 100, 0},
		{1, 100, 1},
		{100, 100, 1},
		{101, 100, 2},
		{2091, 100, 21},
	}
	for _, tt := range tests {
		p := app.MessagePage{Page: app.Page{Number: 1, Size: int(tt.size)}, TotalRecords: tt.total}
		if got := p.TotalPages(); got != tt.want {
			t.Errorf("TotalPages(total %d, size %d) = %d, want %d", tt.total, tt.size, got, tt.want)
		}
	}
}

func TestQueriesListDefaults(t *testing.T) {
	tests := []struct {
		name string
		opts app.ListOptions
		want app.ListOptions
	}{
		{"empty", app.ListOptions{}, app.ListOptions{Sort: app.SortByChannel, Order: app.Ascending}},
		{"sort only", app.ListOptions{Sort: app.SortBySpeed}, app.ListOptions{Sort: app.SortBySpeed, Order: app.Ascending}},
		{"order only", app.ListOptions{Order: app.Descending}, app.ListOptions{Sort: app.SortByChannel, Order: app.Descending}},
		{"both", app.ListOptions{Sort: app.SortByLaunchedAt, Order: app.Descending}, app.ListOptions{Sort: app.SortByLaunchedAt, Order: app.Descending}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := &fakeReader{}
			if _, err := app.NewQueries(reader).List(t.Context(), tt.opts); err != nil {
				t.Fatalf("List: %v", err)
			}
			if reader.gotOpts != tt.want {
				t.Errorf("options = %+v, want %+v", reader.gotOpts, tt.want)
			}
		})
	}
}

func TestQueriesListHidesAwaitingLaunch(t *testing.T) {
	reader := &fakeReader{list: []rocket.Snapshot{
		snapshot(channelA, rocket.StatusInFlight),
		snapshot(channelB, rocket.StatusAwaitingLaunch),
		snapshot(channelC, rocket.StatusExploded),
	}}

	got, err := app.NewQueries(reader).List(t.Context(), app.ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	channels := make([]rocket.Channel, 0, len(got))
	for _, s := range got {
		channels = append(channels, s.Channel)
	}
	if want := []rocket.Channel{channelA, channelC}; !slices.Equal(channels, want) {
		t.Errorf("channels = %v, want %v", channels, want)
	}
}

func TestQueriesListEmptyIsNotNil(t *testing.T) {
	got, err := app.NewQueries(&fakeReader{}).List(t.Context(), app.ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Errorf("rockets = %#v, want empty non-nil slice", got)
	}
}

func TestQueriesListPassesThroughErrors(t *testing.T) {
	readerErr := errors.New("database down")

	got, err := app.NewQueries(&fakeReader{err: readerErr}).List(t.Context(), app.ListOptions{})
	if !errors.Is(err, readerErr) {
		t.Fatalf("err = %v, want %v", err, readerErr)
	}
	if got != nil {
		t.Errorf("rockets = %v, want nil", got)
	}
}

func TestParseSortField(t *testing.T) {
	tests := []struct {
		in      string
		want    app.SortField
		wantErr error
	}{
		{"", app.SortByChannel, nil},
		{"channel", app.SortByChannel, nil},
		{"type", app.SortByType, nil},
		{"speed", app.SortBySpeed, nil},
		{"mission", app.SortByMission, nil},
		{"status", app.SortByStatus, nil},
		{"launchedAt", app.SortByLaunchedAt, nil},
		{"altitude", "", app.ErrInvalidSortField},
		{"Speed", "", app.ErrInvalidSortField},
		{"launched_at", "", app.ErrInvalidSortField},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := app.ParseSortField(tt.in)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("field = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseSortOrder(t *testing.T) {
	tests := []struct {
		in      string
		want    app.SortOrder
		wantErr error
	}{
		{"", app.Ascending, nil},
		{"asc", app.Ascending, nil},
		{"desc", app.Descending, nil},
		{"DESC", "", app.ErrInvalidSortOrder},
		{"sideways", "", app.ErrInvalidSortOrder},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := app.ParseSortOrder(tt.in)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("order = %q, want %q", got, tt.want)
			}
		})
	}
}
