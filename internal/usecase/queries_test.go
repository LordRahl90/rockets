package usecase

import (
	"context"
	"errors"
	"testing"

	"rockets/internal/domain/rocket"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const channelC rocket.Channel = "0e9e9df5-38fd-52e2-916f-c858b9eb4ea5"

type fakeReader struct {
	snapshots map[rocket.Channel]rocket.Snapshot
	list      []rocket.Snapshot
	messages  []MessageRecord
	gotPage   Page
	err       error
	gotOpts   ListOptions
}

func (r *fakeReader) Messages(_ context.Context, _ rocket.Channel, page Page) (MessagePage, error) {
	r.gotPage = page
	return MessagePage{Records: r.messages, Page: page, TotalRecords: int64(len(r.messages))}, nil
}

func (r *fakeReader) Get(_ context.Context, channel rocket.Channel) (rocket.Snapshot, error) {
	if r.err != nil {
		return rocket.Snapshot{}, r.err
	}
	s, ok := r.snapshots[channel]
	if !ok {
		return rocket.Snapshot{}, ErrNotFound
	}
	return s, nil
}

func (r *fakeReader) List(_ context.Context, opts ListOptions) ([]rocket.Snapshot, error) {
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
	queries := NewQueries(reader)

	tests := []struct {
		name    string
		channel rocket.Channel
		wantErr error
	}{
		{"in flight is visible", channelA, nil},
		{"exploded is visible", channelC, nil},
		{"awaiting launch is hidden", channelB, ErrNotFound},
		{"unknown is not found", "00000000-0000-0000-0000-000000000000", ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := queries.Get(t.Context(), tt.channel)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Empty(t, got.Channel)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.channel, got.Channel)
		})
	}
}

func TestQueriesGetPassesThroughErrors(t *testing.T) {
	readerErr := errors.New("database down")

	_, err := NewQueries(&fakeReader{err: readerErr}).Get(t.Context(), channelA)
	require.ErrorIs(t, err, readerErr)
}

func TestQueriesMessages(t *testing.T) {
	records := []MessageRecord{{State: MessageApplied}}
	reader := &fakeReader{
		snapshots: map[rocket.Channel]rocket.Snapshot{
			channelA: snapshot(channelA, rocket.StatusInFlight),
			channelB: snapshot(channelB, rocket.StatusAwaitingLaunch),
		},
		messages: records,
	}
	queries := NewQueries(reader)

	page := Page{Number: 2, Size: 10}
	got, err := queries.Messages(t.Context(), channelA, page)
	require.NoError(t, err)
	require.Len(t, got.Records, 1)
	assert.Equal(t, page, reader.gotPage)
	for _, ch := range []rocket.Channel{channelB, channelC} {
		_, err := queries.Messages(t.Context(), ch, page)
		require.ErrorIs(t, err, ErrNotFound, "channel %s", ch)
	}
	defaults := []struct {
		page, want Page
	}{
		{Page{}, Page{Number: 1, Size: 100}},
		{Page{Number: -2, Size: -5}, Page{Number: 1, Size: 100}},
		{Page{Number: 4, Size: MaxPageSize + 1}, Page{Number: 4, Size: 100}},
	}
	for _, tt := range defaults {
		_, err := queries.Messages(t.Context(), channelA, tt.page)
		require.NoError(t, err, "page %+v", tt.page)
		assert.Equal(t, tt.want, reader.gotPage, "page %+v", tt.page)
	}
}

func TestParsePage(t *testing.T) {
	tests := []struct {
		name, number, size string
		want               Page
	}{
		{"defaults", "", "", Page{Number: 1, Size: 100}},
		{"explicit", "3", "25", Page{Number: 3, Size: 25}},
		{"max size", "1", "100", Page{Number: 1, Size: 100}},
		{"size over max is capped", "2", "101", Page{Number: 2, Size: 100}},
		{"zero page uses default", "0", "10", Page{Number: 1, Size: 10}},
		{"zero size uses default", "2", "0", Page{Number: 2, Size: 100}},
		{"negative values use defaults", "-1", "-20", Page{Number: 1, Size: 100}},
		{"not a number uses default", "two", "ten", Page{Number: 1, Size: 100}},
		{"fraction uses default", "1.5", "10.5", Page{Number: 1, Size: 100}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ParsePage(tt.number, tt.size))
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
		p := MessagePage{Page: Page{Number: 1, Size: int(tt.size)}, TotalRecords: tt.total}
		assert.Equal(t, tt.want, p.TotalPages(), "total %d, size %d", tt.total, tt.size)
	}
}

func TestQueriesListDefaults(t *testing.T) {
	tests := []struct {
		name string
		opts ListOptions
		want ListOptions
	}{
		{"empty", ListOptions{}, ListOptions{Sort: SortByChannel, Order: Ascending}},
		{"sort only", ListOptions{Sort: SortBySpeed}, ListOptions{Sort: SortBySpeed, Order: Ascending}},
		{"order only", ListOptions{Order: Descending}, ListOptions{Sort: SortByChannel, Order: Descending}},
		{
			"both",
			ListOptions{Sort: SortByLaunchedAt, Order: Descending},
			ListOptions{Sort: SortByLaunchedAt, Order: Descending},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := &fakeReader{}
			_, err := NewQueries(reader).List(t.Context(), tt.opts)
			require.NoError(t, err)
			assert.Equal(t, tt.want, reader.gotOpts)
		})
	}
}

func TestQueriesListHidesAwaitingLaunch(t *testing.T) {
	reader := &fakeReader{list: []rocket.Snapshot{
		snapshot(channelA, rocket.StatusInFlight),
		snapshot(channelB, rocket.StatusAwaitingLaunch),
		snapshot(channelC, rocket.StatusExploded),
	}}

	got, err := NewQueries(reader).List(t.Context(), ListOptions{})
	require.NoError(t, err)
	channels := make([]rocket.Channel, 0, len(got))
	for _, s := range got {
		channels = append(channels, s.Channel)
	}
	assert.Equal(t, []rocket.Channel{channelA, channelC}, channels)
}

func TestQueriesListEmptyIsNotNil(t *testing.T) {
	got, err := NewQueries(&fakeReader{}).List(t.Context(), ListOptions{})
	require.NoError(t, err)
	assert.NotNil(t, got)
	assert.Empty(t, got)
}

func TestQueriesListPassesThroughErrors(t *testing.T) {
	readerErr := errors.New("database down")

	got, err := NewQueries(&fakeReader{err: readerErr}).List(t.Context(), ListOptions{})
	require.ErrorIs(t, err, readerErr)
	assert.Nil(t, got)
}

func TestParseSortField(t *testing.T) {
	tests := []struct {
		in      string
		want    SortField
		wantErr error
	}{
		{"", SortByChannel, nil},
		{"channel", SortByChannel, nil},
		{"type", SortByType, nil},
		{"speed", SortBySpeed, nil},
		{"mission", SortByMission, nil},
		{"status", SortByStatus, nil},
		{"launchedAt", SortByLaunchedAt, nil},
		{"altitude", "", ErrInvalidSortField},
		{"Speed", "", ErrInvalidSortField},
		{"launched_at", "", ErrInvalidSortField},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseSortField(tt.in)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseSortOrder(t *testing.T) {
	tests := []struct {
		in      string
		want    SortOrder
		wantErr error
	}{
		{"", Ascending, nil},
		{"asc", Ascending, nil},
		{"desc", Descending, nil},
		{"DESC", "", ErrInvalidSortOrder},
		{"sideways", "", ErrInvalidSortOrder},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseSortOrder(tt.in)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}
