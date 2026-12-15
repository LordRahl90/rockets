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

func TestQueriesGet(t *testing.T) {
	tests := []struct {
		name    string
		reader  *fakeReader
		channel rocket.Channel
		want    rocket.Snapshot
	}{
		{
			"in flight is visible",
			readerWith(snapshot(channelA, rocket.StatusInFlight)),
			channelA,
			rocket.Snapshot{
				Channel: channelA,
				Status:  rocket.StatusInFlight,
				Type:    "Thor-Agena",
				Speed:   500,
				Mission: "SKYLAB",
			},
		},
		{
			"exploded is visible",
			readerWith(snapshot(channelC, rocket.StatusExploded)),
			channelC,
			rocket.Snapshot{
				Channel: channelC,
				Status:  rocket.StatusExploded,
				Type:    "Thor-Agena",
				Speed:   500,
				Mission: "SKYLAB",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewQueries(tt.reader).Get(t.Context(), tt.channel)
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestQueriesGetNotFound(t *testing.T) {
	tests := []struct {
		name    string
		reader  *fakeReader
		channel rocket.Channel
	}{
		{
			"awaiting launch is hidden",
			readerWith(snapshot(channelB, rocket.StatusAwaitingLaunch)),
			channelB,
		},
		{
			"unknown is not found",
			readerWith(snapshot(channelA, rocket.StatusInFlight)),
			"00000000-0000-0000-0000-000000000000",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewQueries(tt.reader).Get(t.Context(), tt.channel)
			require.ErrorIs(t, err, ErrNotFound)

			assert.Equal(t, rocket.Snapshot{}, got)
		})
	}
}

func TestQueriesGetPassesThroughErrors(t *testing.T) {
	readerErr := errors.New("database down")

	_, err := NewQueries(&fakeReader{
		err: readerErr,
	}).Get(t.Context(), channelA)
	require.ErrorIs(t, err, readerErr)
}

func TestQueriesMessages(t *testing.T) {
	reader := &fakeReader{
		snapshots: map[rocket.Channel]rocket.Snapshot{
			channelA: snapshot(channelA, rocket.StatusInFlight),
		},
		messages: []MessageRecord{
			{
				State: MessageApplied,
			},
		},
	}
	want := MessagePage{
		Records: []MessageRecord{
			{
				State: MessageApplied,
			},
		},
		Page: Page{
			Number: 2,
			Size:   10,
		},
		TotalRecords: 1,
	}

	got, err := NewQueries(reader).Messages(t.Context(), channelA, Page{
		Number: 2,
		Size:   10,
	})
	require.NoError(t, err)

	assert.Equal(t, want, got)
	assert.Equal(t, Page{
		Number: 2,
		Size:   10,
	}, reader.gotPage)
}

func TestQueriesMessagesNotFound(t *testing.T) {
	tests := []struct {
		name    string
		reader  *fakeReader
		channel rocket.Channel
	}{
		{
			"awaiting launch is hidden",
			readerWith(snapshot(channelB, rocket.StatusAwaitingLaunch)),
			channelB,
		},
		{
			"unknown is not found",
			readerWith(snapshot(channelA, rocket.StatusInFlight)),
			channelC,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewQueries(tt.reader).Messages(t.Context(), tt.channel, Page{
				Number: 1,
				Size:   10,
			})
			require.ErrorIs(t, err, ErrNotFound)

			assert.Equal(t, MessagePage{}, got)
			assert.Equal(t, Page{}, tt.reader.gotPage)
		})
	}
}

func TestQueriesMessagesPageDefaults(t *testing.T) {
	tests := []struct {
		name     string
		reader   *fakeReader
		page     Page
		wantPage Page
		want     MessagePage
	}{
		{
			"zero values",
			readerWith(snapshot(channelA, rocket.StatusInFlight)),
			Page{},
			Page{
				Number: 1,
				Size:   100,
			},
			MessagePage{
				Page: Page{
					Number: 1,
					Size:   100,
				},
			},
		},
		{
			"negative values",
			readerWith(snapshot(channelA, rocket.StatusInFlight)),
			Page{
				Number: -2,
				Size:   -5,
			},
			Page{
				Number: 1,
				Size:   100,
			},
			MessagePage{
				Page: Page{
					Number: 1,
					Size:   100,
				},
			},
		},
		{
			"size over max is capped",
			readerWith(snapshot(channelA, rocket.StatusInFlight)),
			Page{
				Number: 4,
				Size:   MaxPageSize + 1,
			},
			Page{
				Number: 4,
				Size:   100,
			},
			MessagePage{
				Page: Page{
					Number: 4,
					Size:   100,
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewQueries(tt.reader).Messages(t.Context(), channelA, tt.page)
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantPage, tt.reader.gotPage)
		})
	}
}

func TestParsePage(t *testing.T) {
	tests := []struct {
		name   string
		number string
		size   string
		want   Page
	}{
		{
			"defaults",
			"",
			"",
			Page{
				Number: 1,
				Size:   100,
			},
		},
		{
			"explicit",
			"3",
			"25",
			Page{
				Number: 3,
				Size:   25,
			},
		},
		{
			"max size",
			"1",
			"100",
			Page{
				Number: 1,
				Size:   100,
			},
		},
		{
			"size over max is capped",
			"2",
			"101",
			Page{
				Number: 2,
				Size:   100,
			},
		},
		{
			"zero page uses default",
			"0",
			"10",
			Page{
				Number: 1,
				Size:   10,
			},
		},
		{
			"zero size uses default",
			"2",
			"0",
			Page{
				Number: 2,
				Size:   100,
			},
		},
		{
			"negative values use defaults",
			"-1",
			"-20",
			Page{
				Number: 1,
				Size:   100,
			},
		},
		{
			"not a number uses default",
			"two",
			"ten",
			Page{
				Number: 1,
				Size:   100,
			},
		},
		{
			"fraction uses default",
			"1.5",
			"10.5",
			Page{
				Number: 1,
				Size:   100,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ParsePage(tt.number, tt.size))
		})
	}
}

func TestMessagePageTotalPages(t *testing.T) {
	tests := []struct {
		name string
		page MessagePage
		want int64
	}{
		{
			"no records",
			MessagePage{
				Page: Page{
					Number: 1,
					Size:   100,
				},
				TotalRecords: 0,
			},
			0,
		},
		{
			"one record",
			MessagePage{
				Page: Page{
					Number: 1,
					Size:   100,
				},
				TotalRecords: 1,
			},
			1,
		},
		{
			"exactly one full page",
			MessagePage{
				Page: Page{
					Number: 1,
					Size:   100,
				},
				TotalRecords: 100,
			},
			1,
		},
		{
			"one record over a page",
			MessagePage{
				Page: Page{
					Number: 1,
					Size:   100,
				},
				TotalRecords: 101,
			},
			2,
		},
		{
			"many pages",
			MessagePage{
				Page: Page{
					Number: 1,
					Size:   100,
				},
				TotalRecords: 2091,
			},
			21,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.page.TotalPages())
		})
	}
}

func TestQueriesListDefaults(t *testing.T) {
	tests := []struct {
		name string
		opts ListOptions
		want ListOptions
	}{
		{
			"empty",
			ListOptions{},
			ListOptions{
				Sort:  SortByChannel,
				Order: Ascending,
			},
		},
		{
			"sort only",
			ListOptions{
				Sort: SortBySpeed,
			},
			ListOptions{
				Sort:  SortBySpeed,
				Order: Ascending,
			},
		},
		{
			"order only",
			ListOptions{
				Order: Descending,
			},
			ListOptions{
				Sort:  SortByChannel,
				Order: Descending,
			},
		},
		{
			"both",
			ListOptions{
				Sort:  SortByLaunchedAt,
				Order: Descending,
			},
			ListOptions{
				Sort:  SortByLaunchedAt,
				Order: Descending,
			},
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

func TestQueriesList(t *testing.T) {
	tests := []struct {
		name   string
		stored []rocket.Snapshot
		want   []rocket.Snapshot
	}{
		{
			"hides awaiting launch",
			[]rocket.Snapshot{
				snapshot(channelA, rocket.StatusInFlight),
				snapshot(channelB, rocket.StatusAwaitingLaunch),
				snapshot(channelC, rocket.StatusExploded),
			},
			[]rocket.Snapshot{
				{
					Channel: channelA,
					Status:  rocket.StatusInFlight,
					Type:    "Thor-Agena",
					Speed:   500,
					Mission: "SKYLAB",
				},
				{
					Channel: channelC,
					Status:  rocket.StatusExploded,
					Type:    "Thor-Agena",
					Speed:   500,
					Mission: "SKYLAB",
				},
			},
		},
		{
			"empty is not nil",
			nil,
			[]rocket.Snapshot{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewQueries(&fakeReader{
				list: tt.stored,
			}).List(t.Context(), ListOptions{})
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestQueriesListPassesThroughErrors(t *testing.T) {
	readerErr := errors.New("database down")

	got, err := NewQueries(&fakeReader{
		err: readerErr,
	}).List(t.Context(), ListOptions{})
	require.ErrorIs(t, err, readerErr)
	assert.Nil(t, got)
}

func TestParseSortField(t *testing.T) {
	tests := []struct {
		in   string
		want SortField
	}{
		{
			"",
			SortByChannel,
		},
		{
			"channel",
			SortByChannel,
		},
		{
			"type",
			SortByType,
		},
		{
			"speed",
			SortBySpeed,
		},
		{
			"mission",
			SortByMission,
		},
		{
			"status",
			SortByStatus,
		},
		{
			"launchedAt",
			SortByLaunchedAt,
		},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseSortField(tt.in)
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseSortFieldInvalid(t *testing.T) {
	for _, in := range []string{
		"altitude",
		"Speed",
		"launched_at",
	} {
		t.Run(in, func(t *testing.T) {
			got, err := ParseSortField(in)
			require.ErrorIs(t, err, ErrInvalidSortField)

			assert.Empty(t, got)
		})
	}
}

func TestParseSortOrder(t *testing.T) {
	tests := []struct {
		in   string
		want SortOrder
	}{
		{
			"",
			Ascending,
		},
		{
			"asc",
			Ascending,
		},
		{
			"desc",
			Descending,
		},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseSortOrder(tt.in)
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseSortOrderInvalid(t *testing.T) {
	for _, in := range []string{
		"DESC",
		"sideways",
	} {
		t.Run(in, func(t *testing.T) {
			got, err := ParseSortOrder(in)
			require.ErrorIs(t, err, ErrInvalidSortOrder)

			assert.Empty(t, got)
		})
	}
}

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
	return MessagePage{
		Records:      r.messages,
		Page:         page,
		TotalRecords: int64(len(r.messages)),
	}, nil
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

func readerWith(snapshots ...rocket.Snapshot) *fakeReader {
	r := &fakeReader{
		snapshots: map[rocket.Channel]rocket.Snapshot{},
	}
	for _, s := range snapshots {
		r.snapshots[s.Channel] = s
	}
	return r
}

func snapshot(channel rocket.Channel, status rocket.Status) rocket.Snapshot {
	return rocket.Snapshot{
		Channel: channel,
		Status:  status,
		Type:    "Thor-Agena",
		Mission: "SKYLAB",
		Speed:   500,
	}
}
