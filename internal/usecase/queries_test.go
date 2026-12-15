package usecase_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"rockets/internal/domain/rocket"
	"rockets/internal/usecase"
)

const channelC rocket.Channel = "0e9e9df5-38fd-52e2-916f-c858b9eb4ea5"

type fakeReader struct {
	snapshots map[rocket.Channel]rocket.Snapshot
	list      []rocket.Snapshot
	messages  []usecase.MessageRecord
	gotPage   usecase.Page
	err       error
	gotOpts   usecase.ListOptions
}

func (r *fakeReader) Messages(_ context.Context, _ rocket.Channel, page usecase.Page) (usecase.MessagePage, error) {
	r.gotPage = page
	return usecase.MessagePage{Records: r.messages, Page: page, TotalRecords: int64(len(r.messages))}, nil
}

func (r *fakeReader) Get(_ context.Context, channel rocket.Channel) (rocket.Snapshot, error) {
	if r.err != nil {
		return rocket.Snapshot{}, r.err
	}
	s, ok := r.snapshots[channel]
	if !ok {
		return rocket.Snapshot{}, usecase.ErrNotFound
	}
	return s, nil
}

func (r *fakeReader) List(_ context.Context, opts usecase.ListOptions) ([]rocket.Snapshot, error) {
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
	queries := usecase.NewQueries(reader)

	tests := []struct {
		name    string
		channel rocket.Channel
		wantErr error
	}{
		{"in flight is visible", channelA, nil},
		{"exploded is visible", channelC, nil},
		{"awaiting launch is hidden", channelB, usecase.ErrNotFound},
		{"unknown is not found", "00000000-0000-0000-0000-000000000000", usecase.ErrNotFound},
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

	_, err := usecase.NewQueries(&fakeReader{err: readerErr}).Get(t.Context(), channelA)
	if !errors.Is(err, readerErr) {
		t.Fatalf("err = %v, want %v", err, readerErr)
	}
}

func TestQueriesMessages(t *testing.T) {
	records := []usecase.MessageRecord{{State: usecase.MessageApplied}}
	reader := &fakeReader{
		snapshots: map[rocket.Channel]rocket.Snapshot{
			channelA: snapshot(channelA, rocket.StatusInFlight),
			channelB: snapshot(channelB, rocket.StatusAwaitingLaunch),
		},
		messages: records,
	}
	queries := usecase.NewQueries(reader)

	page := usecase.Page{Number: 2, Size: 10}
	got, err := queries.Messages(t.Context(), channelA, page)
	if err != nil || len(got.Records) != 1 {
		t.Fatalf("Messages(launched) = %v, %v; want 1 record", got, err)
	}
	if reader.gotPage != page {
		t.Errorf("reader got page %+v, want %+v", reader.gotPage, page)
	}
	for _, ch := range []rocket.Channel{channelB, channelC} {
		if _, err := queries.Messages(t.Context(), ch, page); !errors.Is(err, usecase.ErrNotFound) {
			t.Errorf("Messages(%s) err = %v, want ErrNotFound", ch, err)
		}
	}
	defaults := []struct {
		page, want usecase.Page
	}{
		{usecase.Page{}, usecase.Page{Number: 1, Size: 100}},
		{usecase.Page{Number: -2, Size: -5}, usecase.Page{Number: 1, Size: 100}},
		{usecase.Page{Number: 4, Size: usecase.MaxPageSize + 1}, usecase.Page{Number: 4, Size: 100}},
	}
	for _, tt := range defaults {
		if _, err := queries.Messages(t.Context(), channelA, tt.page); err != nil {
			t.Fatalf("Messages(page %+v): %v", tt.page, err)
		}
		if reader.gotPage != tt.want {
			t.Errorf("Messages(page %+v) asked the reader for %+v, want %+v", tt.page, reader.gotPage, tt.want)
		}
	}
}

func TestParsePage(t *testing.T) {
	tests := []struct {
		name, number, size string
		want               usecase.Page
	}{
		{"defaults", "", "", usecase.Page{Number: 1, Size: 100}},
		{"explicit", "3", "25", usecase.Page{Number: 3, Size: 25}},
		{"max size", "1", "100", usecase.Page{Number: 1, Size: 100}},
		{"size over max is capped", "2", "101", usecase.Page{Number: 2, Size: 100}},
		{"zero page uses default", "0", "10", usecase.Page{Number: 1, Size: 10}},
		{"zero size uses default", "2", "0", usecase.Page{Number: 2, Size: 100}},
		{"negative values use defaults", "-1", "-20", usecase.Page{Number: 1, Size: 100}},
		{"not a number uses default", "two", "ten", usecase.Page{Number: 1, Size: 100}},
		{"fraction uses default", "1.5", "10.5", usecase.Page{Number: 1, Size: 100}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := usecase.ParsePage(tt.number, tt.size); got != tt.want {
				t.Errorf("ParsePage(%q, %q) = %+v, want %+v", tt.number, tt.size, got, tt.want)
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
		p := usecase.MessagePage{Page: usecase.Page{Number: 1, Size: int(tt.size)}, TotalRecords: tt.total}
		if got := p.TotalPages(); got != tt.want {
			t.Errorf("TotalPages(total %d, size %d) = %d, want %d", tt.total, tt.size, got, tt.want)
		}
	}
}

func TestQueriesListDefaults(t *testing.T) {
	tests := []struct {
		name string
		opts usecase.ListOptions
		want usecase.ListOptions
	}{
		{"empty", usecase.ListOptions{}, usecase.ListOptions{Sort: usecase.SortByChannel, Order: usecase.Ascending}},
		{"sort only", usecase.ListOptions{Sort: usecase.SortBySpeed}, usecase.ListOptions{Sort: usecase.SortBySpeed, Order: usecase.Ascending}},
		{"order only", usecase.ListOptions{Order: usecase.Descending}, usecase.ListOptions{Sort: usecase.SortByChannel, Order: usecase.Descending}},
		{"both", usecase.ListOptions{Sort: usecase.SortByLaunchedAt, Order: usecase.Descending}, usecase.ListOptions{Sort: usecase.SortByLaunchedAt, Order: usecase.Descending}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := &fakeReader{}
			if _, err := usecase.NewQueries(reader).List(t.Context(), tt.opts); err != nil {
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

	got, err := usecase.NewQueries(reader).List(t.Context(), usecase.ListOptions{})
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
	got, err := usecase.NewQueries(&fakeReader{}).List(t.Context(), usecase.ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Errorf("rockets = %#v, want empty non-nil slice", got)
	}
}

func TestQueriesListPassesThroughErrors(t *testing.T) {
	readerErr := errors.New("database down")

	got, err := usecase.NewQueries(&fakeReader{err: readerErr}).List(t.Context(), usecase.ListOptions{})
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
		want    usecase.SortField
		wantErr error
	}{
		{"", usecase.SortByChannel, nil},
		{"channel", usecase.SortByChannel, nil},
		{"type", usecase.SortByType, nil},
		{"speed", usecase.SortBySpeed, nil},
		{"mission", usecase.SortByMission, nil},
		{"status", usecase.SortByStatus, nil},
		{"launchedAt", usecase.SortByLaunchedAt, nil},
		{"altitude", "", usecase.ErrInvalidSortField},
		{"Speed", "", usecase.ErrInvalidSortField},
		{"launched_at", "", usecase.ErrInvalidSortField},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := usecase.ParseSortField(tt.in)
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
		want    usecase.SortOrder
		wantErr error
	}{
		{"", usecase.Ascending, nil},
		{"asc", usecase.Ascending, nil},
		{"desc", usecase.Descending, nil},
		{"DESC", "", usecase.ErrInvalidSortOrder},
		{"sideways", "", usecase.ErrInvalidSortOrder},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := usecase.ParseSortOrder(tt.in)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("order = %q, want %q", got, tt.want)
			}
		})
	}
}
