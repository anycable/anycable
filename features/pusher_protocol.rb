# frozen_string_literal: true

require "json"
require "openssl"

module WSDirector
  module Protocols
    # Pusher protocol helpers: socket IDs are assigned by the server,
    # so private/presence channels auth must be calculated at runtime
    class Pusher < Base
      def pusher_connect(step)
        timeout = step.fetch("timeout", 5).to_f
        start = Time.now.to_f

        log { "Waiting for pusher:connection_established" }

        client.each_message do |msg, id|
          payload = JSON.parse(msg)

          if payload["event"] == "pusher:connection_established"
            client.consumed(id)
            @socket_id = JSON.parse(payload["data"]).fetch("socket_id")
            break
          end

          raise ReceiveTimeoutError if Time.now.to_f - start > timeout
        end

        log(:done) { "Connected with socket_id: #{@socket_id}" }
      end

      def pusher_subscribe(step)
        raise Error, "pusher_connect must be called before pusher_subscribe" unless @socket_id

        channel = step.fetch("channel")
        channel_data = step["channel_data"]

        str = [@socket_id, channel, channel_data].compact.join(":")
        signature = OpenSSL::HMAC.hexdigest(OpenSSL::Digest.new("SHA256"), step.fetch("secret"), str)

        data = {channel: channel, auth: "#{step.fetch("key")}:#{signature}"}
        data[:channel_data] = channel_data if channel_data

        client.send({event: "pusher:subscribe", data: data}.to_json)

        log(nil) { "Subscribed to #{channel}" }
      end
    end
  end
end
