# frozen_string_literal: true

require "ipaddr"
require "json"
require "net/http"
require "uri"
require "zlib"

module Visionary
  module Store
    # Sends rows to the Visionary server for a visionary:// URL (sdks/SPEC.md,
    # "Pushing over HTTP"). Table, columns and rows are read back out of the
    # SDK's own INSERTs. The server creates the tables and deletes old rows.
    class Push
      PATH = "/api/ingest/push"
      # Splits a batch into requests; the server takes 16 MB
      MAX_JSON = 4 << 20
      TIMEOUT = 30
      PARALLEL = 4
      # How long the row writer keeps retrying one batch
      RETRY_FOR = 60

      INSERT = /\AINSERT INTO (\w+) \(([^)]*)\)/
      SETTING = /FROM visionary_settings WHERE name (LIKE|=) '([^'%]*)%?'\z/

      # status is nil when no answer came.
      class Error < StandardError
        attr_reader :status, :retry_after

        def initialize(message, status: nil, retry_after: 0)
          super("visionary push: #{status && "status #{status}: "}#{message}")
          @status = status
          @retry_after = retry_after
        end

        def retryable? = status.nil? || status == 429 || status == 408 || status >= 500
      end

      # Also matches quoted or misspelled ones, so that the error about them is ours
      # and leaves the key out.
      def self.url?(raw) = raw.match?(/\A\W*visionary:/i)

      # environment is the URL's, as written, or nil.
      attr_reader :base, :environment

      def initialize(raw, logger = nil)
        parse(raw)
        @logger = logger
        reset
      end

      def dialect = "push"
      def string_params? = false
      def parallel = PARALLEL

      def exec_script(_statements) = nil
      def exec(_sql) = nil
      def column_names(_sql) = []
      def changes(_sql, _args) = 0

      def batch(stmts)
        requests(stmts) do |body|
          rejected = call(Net::HTTP::Post, "/rows", body)["rejected"].to_i
          warn_rejected(rejected) if rejected.positive?
        end
      end

      # Only settings can be read.
      def rows(sql)
        m = SETTING.match(sql) or raise ArgumentError, "visionary push: this read is not available"
        by = m[1] == "LIKE" ? "prefix" : "name"
        settings = Array(call(Net::HTTP::Get, "/settings?#{by}=#{URI.encode_www_form_component(m[2])}")["settings"])
        by == "name" ? settings.map { |_, value| [value] } : settings
      end

      # Seconds to wait after this many attempts and seconds, or nil to give up.
      def retry_wait(error, attempt, elapsed = 0)
        return nil unless error.is_a?(Error) && error.retryable?
        wait = [[2**(attempt - 1), 10].min, [error.retry_after, 30].min].max
        wait if elapsed + wait <= RETRY_FOR
      end

      # The parent's connections are its own to use and close.
      def after_fork
        (@inherited ||= []).concat(@idle)
        reset
      end

      def close
        @mutex.synchronize { @idle.dup.tap { @idle.clear } }.each { |http| finish(http) }
      end

      # The default would show the key.
      def inspect = "#<#{self.class}>"

      private

      def reset
        @mutex = Mutex.new
        @idle = []
        @warned = false
      end

      def parse(raw)
        u = begin
          URI.parse(raw.strip)
        rescue URI::Error
          nil # its message repeats the URL, key included
        end
        unless u && u.scheme.to_s.casecmp?("visionary") && !u.hostname.to_s.empty? && !u.user.to_s.empty?
          raise ConfigError, "visionary: the visionary:// URL is not valid; copy it again from " \
                             "Settings → API keys (visionary://KEY@host?environment=production)"
        end
        query = URI.decode_www_form(u.query.to_s)
        @tls = case query.assoc("tls")&.last.to_s.downcase
               when "" then !loopback?(u.hostname)
               when "on", "true", "1" then true
               when "off", "false", "0" then false
               else raise ConfigError, "visionary: tls in the visionary:// URL must be on or off"
               end
        @host = u.hostname
        @port = u.port || (@tls ? 443 : 80)
        @path = u.path.to_s.sub(%r{/+\z}, "") + PATH
        @base = "#{@tls ? 'https' : 'http'}://#{u.host}#{":#{u.port}" if u.port}#{@path}"
        @key = URI.decode_www_form_component(u.user.gsub("+", "%2B"))
        @environment = query.assoc("environment")&.last.then { |v| v.to_s.empty? ? nil : v }
      end

      def loopback?(host)
        host = host.downcase
        return true if host == "localhost" || host.end_with?(".localhost")
        IPAddr.new(host).loopback?
      rescue IPAddr::Error
        false
      end

      # Yields one JSON body per request. The same stmts always give the same
      # bytes: the server knows a retry by them.
      def requests(stmts)
        tables = []
        size = 0
        flush = lambda do
          yield %({"tables":[#{tables.map { |head, rows| "#{head}#{rows.join(',')}]}" }.join(',')}]})
          tables = []
          size = 0
        end
        stmts.each do |sql, args|
          m = INSERT.match(sql) or raise ArgumentError, "visionary push: not an insert"
          cols = m[2].split(", ")
          head = %({"table":#{JSON.generate(m[1])},"columns":#{JSON.generate(cols)},"rows":[)
          rows = nil
          args.each_slice(cols.size) do |values|
            row = JSON.generate(values.map { |v| value(v) })
            if size.positive? && size + row.bytesize + head.bytesize + 20 > MAX_JSON
              flush.call
              rows = nil
            end
            unless rows
              tables << [head, rows = []]
              size += head.bytesize + 3
            end
            rows << row
            size += row.bytesize + 1
          end
        end
        flush.call unless tables.empty?
      end

      # JSON has no form for NaN, infinities and binary strings.
      def value(v)
        case v
        when Float then v.finite? ? v : nil
        when String then Visionary.utf8(v)
        else v
        end
      end

      def warn_rejected(count)
        @mutex.synchronize do
          return if @warned
          @warned = true
        end
        @logger&.warn("visionary: the server did not take every row; it may be older than this SDK (rejected=#{count})")
      end

      def call(type, path, body = nil)
        req = type.new(@path + path)
        req["Authorization"] = "Bearer #{@key}"
        if body
          req["Content-Type"] = "application/json"
          req["Content-Encoding"] = "gzip"
          req.body = Zlib.gzip(body, level: Zlib::BEST_SPEED)
        end
        res = unrecorded { request(req) }
        said = begin
          JSON.parse(res.body.to_s)
        rescue JSON::ParserError
          nil
        end
        status = res.code.to_i
        raise failure(res, status, said) unless status == 200
        return said if said.is_a?(Hash)

        raise Error.new("the answer is not from a Visionary server with data push; check the host in the URL " \
                        "and the server's version", status: 404)
      end

      def failure(res, status, said)
        message = if (300..399).cover?(status)
                    "the server redirects; use the address it redirects to in the visionary:// URL"
                  elsif said.is_a?(Hash) && said["error"].is_a?(String) && !said["error"].empty?
                    said["error"]
                  else
                    res.message.to_s
                  end
        Error.new(message, status: status, retry_after: [res["Retry-After"].to_i, 0].max)
      end

      # Keeps the SDK's Net::HTTP hook away on any thread.
      def unrecorded
        before = Thread.current[Telemetry::INTERNAL]
        Thread.current[Telemetry::INTERNAL] = true
        yield
      ensure
        Thread.current[Telemetry::INTERNAL] = before
      end

      def request(req)
        http = @mutex.synchronize { @idle.pop } || connect
        res = http.request(req)
        kept = @mutex.synchronize { @idle.size < PARALLEL && @idle.push(http) }
        res
      rescue StandardError => e
        raise Error, "#{e.class}: #{e.message}"
      ensure
        finish(http) if http && !kept
      end

      def connect
        http = Net::HTTP.new(@host, @port)
        http.use_ssl = @tls
        http.open_timeout = http.read_timeout = http.write_timeout = TIMEOUT
        http.keep_alive_timeout = 30
        http.start
      end

      def finish(http)
        http.finish if http.started?
      rescue StandardError
        nil
      end
    end
  end
end
