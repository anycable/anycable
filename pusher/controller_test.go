package pusher

import (
	"context"
	"log/slog"
	"testing"

	"github.com/anycable/anycable-go/common"
	"github.com/anycable/anycable-go/mocks"
	"github.com/anycable/anycable-go/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestPusherController(t *testing.T) {
	env := common.NewSessionEnv("ws://demo.anycable.io/pusher/app-id", &map[string]string{"cookie": "val=1;"})
	conf := NewConfig()
	bro := mocks.Broker{}
	ctrl := NewController(&bro, &conf, slog.Default())

	bro.On("SupportsPresence").Return(true)
	bro.On("PresenceInfo", mock.Anything).Return(&common.PresenceInfo{
		Type:  common.PresenceInfoType,
		Total: 1,
		Records: []*common.PresenceEvent{
			{
				ID:   "a2",
				Info: map[string]interface{}{"name": "alice"},
			},
		},
	}, nil)

	t.Run("Subscribe private (success)", func(t *testing.T) {
		channel := `{"channel":"$pusher","stream":"private-party"}`

		env.MergeChannelState(channel, &map[string]string{verifiedStateField: "1"})

		res, err := ctrl.Subscribe(context.Background(), "1234.1234", env, "name=jack", channel)

		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, common.SUCCESS, res.Status)
		assert.Equal(t, []string{common.ConfirmationMessage(channel)}, res.Transmissions)
		assert.Equal(t, []string{"private-party"}, res.Streams)
		assert.Equal(t, "private-party", res.IState[common.WHISPER_STREAM_STATE])
		assert.Equal(t, "", res.IState[common.PRESENCE_STREAM_STATE])
		assert.Equal(t, -1, res.DisconnectInterest)
	})

	t.Run("Subscribe presence (success)", func(t *testing.T) {
		channel := `{"channel":"$pusher","stream":"presence-room"}`

		env.MergeChannelState(channel, &map[string]string{
			"channel_data":     `{"user_id":"b4","user_info":{"name":"bob"}}`,
			verifiedStateField: "1",
		})

		res, err := ctrl.Subscribe(context.Background(), "1234.1234", env, "name=jack", channel)

		confirmationMsg := &common.Reply{
			Type:       common.ConfirmedType,
			Identifier: channel,
			Message:    `{"presence":{"count":2,"ids":["a2","b4"],"hash":{"a2":{"name":"alice"},"b4":{"name":"bob"}}}}`,
		}
		confirmation := string(utils.ToJSON(confirmationMsg))

		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, common.SUCCESS, res.Status)
		assert.Equal(t, []string{confirmation}, res.Transmissions)
		assert.Equal(t, []string{"presence-room"}, res.Streams)
		assert.Equal(t, "presence-room", res.IState[common.WHISPER_STREAM_STATE])
		assert.Equal(t, "presence-room", res.IState[common.PRESENCE_STREAM_STATE])
		assert.Equal(t, -1, res.DisconnectInterest)
		assert.Equal(t, &common.StreamMessageMetadata{ExcludeSocket: "1234.1234"}, res.Presence.Meta)
		assert.Equal(t, "b4", res.Presence.ID)
		assert.Equal(t, common.PresenceJoinType, res.Presence.Type)
		assert.Equal(t, map[string]interface{}{"name": "bob"}, res.Presence.Info)
	})

	t.Run("Subscribe presence (numeric user_id)", func(t *testing.T) {
		channel := `{"channel":"$pusher","stream":"presence-numeric"}`

		// The last one doesn't fit into float64
		for _, id := range []string{"42", "1.50", "9007199254740993"} {
			env.MergeChannelState(channel, &map[string]string{
				"channel_data":     `{"user_id":` + id + `,"user_info":{"name":"bob"}}`,
				verifiedStateField: "1",
			})

			res, err := ctrl.Subscribe(context.Background(), "1234.1234", env, "name=jack", channel)

			require.NoError(t, err)
			require.Equal(t, common.SUCCESS, res.Status)
			assert.Equal(t, id, res.Presence.ID)
			assert.Contains(t, res.Transmissions[0], `\"ids\":[\"a2\",\"`+id+`\"]`)
		}
	})

	t.Run("Subscribe presence (invalid channel_data)", func(t *testing.T) {
		channel := `{"channel":"$pusher","stream":"presence-invalid"}`

		for _, data := range []string{
			`{"user_id":""}`,
			`{"user_id":null}`,
			`{"user_id":true}`,
			`{"user_id":{"id":1}}`,
			`{"user_info":{"name":"bob"}}`,
			`not json`,
		} {
			env.MergeChannelState(channel, &map[string]string{"channel_data": data, verifiedStateField: "1"})

			res, err := ctrl.Subscribe(context.Background(), "1234.1234", env, "name=jack", channel)

			require.Error(t, err, data)
			require.Equal(t, common.FAILURE, res.Status, data)
			assert.Equal(t, []string{common.RejectionMessage(channel)}, res.Transmissions)
			assert.Nil(t, res.Presence)
		}
	})

	t.Run("Subscribe private/presence (unverified)", func(t *testing.T) {
		for _, channel := range []string{
			`{"channel":"$pusher","stream":"private-secret"}`,
			`{"channel":"$pusher","stream":"presence-secret"}`,
		} {
			res, err := ctrl.Subscribe(context.Background(), "1234.1234", env, "name=jack", channel)

			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, common.FAILURE, res.Status)
			assert.Equal(t, []string{common.RejectionMessage(channel)}, res.Transmissions)
			assert.Nil(t, res.Streams)
			assert.Nil(t, res.IState)
		}
	})

	t.Run("Subscribe private (failure)", func(t *testing.T) {
		channel := `{"channel":"$pusher","stream":""}`

		res, err := ctrl.Subscribe(context.Background(), "1234.1234", env, "name=jack", channel)

		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, common.FAILURE, res.Status)
		assert.Equal(t, []string{common.RejectionMessage(channel)}, res.Transmissions)
	})

	t.Run("Subscribe public (success)", func(t *testing.T) {
		channel := `{"channel":"$pusher","stream":"all-chat"}`

		res, err := ctrl.Subscribe(context.Background(), "1234.1234", env, "name=jack", channel)

		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, common.SUCCESS, res.Status)
		assert.Equal(t, []string{common.ConfirmationMessage(channel)}, res.Transmissions)
		assert.Equal(t, []string{"all-chat"}, res.Streams)
		assert.Nil(t, res.IState)
		assert.Equal(t, -1, res.DisconnectInterest)
	})

	t.Run("Unsubscribe", func(t *testing.T) {
		channel := `{"channel":"$pusher","stream":"private-party"}`

		res, err := ctrl.Unsubscribe(context.Background(), "1234.1234", env, "name=jack", channel)

		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, common.SUCCESS, res.Status)
		assert.Equal(t, []string{}, res.Transmissions)
		assert.Equal(t, []string{}, res.Streams)
		assert.Equal(t, true, res.StopAllStreams)
	})
}

func TestPublicChannelRestrictions(t *testing.T) {
	for _, tc := range []struct {
		name      string
		disabled  bool
		namespace string
		channel   string
		allowed   bool
	}{
		{"disabled", true, "", "news", false},
		{"disabled overrides namespace", true, "pub_", "pub_news", false},
		{"matching prefix", false, "pub_", "pub_news", true},
		{"missing prefix", false, "pub_", "news", false},
		{"embedded prefix", false, "pub_", "other_pub_news", false},
		{"case sensitive", false, "pub_", "PUB_news", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conf := NewConfig()
			conf.NoPublicChannels = tc.disabled
			conf.PublicNamespace = tc.namespace
			ctrl := NewController(nil, &conf, slog.Default())
			res, err := ctrl.Subscribe(t.Context(), "123", nil, "", channelToIdentifier(tc.channel))
			require.NoError(t, err)
			if tc.allowed {
				require.Equal(t, common.SUCCESS, res.Status)
				assert.Equal(t, []string{tc.channel}, res.Streams)
				return
			}

			require.Equal(t, common.FAILURE, res.Status)
			assert.Empty(t, res.Streams)
			assert.False(t, res.Disconnect)
			require.Len(t, res.Transmissions, 1)
			frame, err := NewEncoder().EncodeTransmission(res.Transmissions[0])
			require.NoError(t, err)
			assert.JSONEq(t, `{"event":"pusher:subscription_error","channel":"`+tc.channel+`","data":{"type":"AuthError","status":403,"error":"Public channel subscription forbidden"}}`, string(frame.Payload))
		})
	}
}

func TestRestrictedPusherAuthenticatedChannels(t *testing.T) {
	conf := NewConfig()
	conf.NoPublicChannels = true
	conf.PublicNamespace = "pub_"
	bro := mocks.Broker{}
	bro.On("SupportsPresence").Return(true)
	bro.On("PresenceInfo", "presence-news").Return(&common.PresenceInfo{}, nil)
	ctrl := NewController(&bro, &conf, slog.Default())
	env := common.NewSessionEnv("/app", &map[string]string{})

	for _, channel := range []string{"private-news", "presence-news"} {
		id := channelToIdentifier(channel)
		res, err := ctrl.Subscribe(t.Context(), "123", env, "", id)
		require.NoError(t, err)
		require.Equal(t, common.FAILURE, res.Status)
		assert.Empty(t, res.Streams)

		env.MergeChannelState(id, &map[string]string{verifiedStateField: "1"})
		res, err = ctrl.Subscribe(t.Context(), "123", env, "", id)
		require.NoError(t, err)
		require.Equal(t, common.SUCCESS, res.Status)
		assert.Equal(t, []string{channel}, res.Streams)
	}
}
