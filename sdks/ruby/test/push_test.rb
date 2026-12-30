# frozen_string_literal: true

require "json"
require "minitest/autorun"
require "socket"
require "visionary"
require "zlib"

class PushTest < Minitest::Test
  Push = Visionary::Store::Push
  Seen = Struct.new(:line, :headers, :raw, :body)

  class Recorder
    attr_reader :lines

    def initialize = @lines = []
    %i[debug info warn error].each { |m| define_method(m) { |msg = nil| @lines << "#{m} #{msg}" } }
  end

  # A keep-alive HTTP server that notes what it gets. Queued answers in fail
  # ([status, headers, body]) go out first.
  class Server
    attr_reader :port, :connections, :fail
    attr_accessor :delay

    def initialize
      @tcp = TCPServer.new("127.0.0.1", 0)
      @port = @tcp.addr[1]
      @seen = Queue.new
      @fail = Queue.new
      @connections = 0
      @thread = Thread.new do
        loop do
          client = @tcp.accept
          @connections += 1
          Thread.new { serve(client) }
        end
      rescue IOError, SystemCallError
        nil
      end
    end

    def seen = Array.new(@seen.size) { @seen.pop.tap { |s| @seen << s } }
    def bodies = seen.map(&:body).compact

    def close
      @tcp.close
      @thread.join(1)
    end

    private

    def serve(io)
      while (line = io.gets)
        headers = {}
        while (h = io.gets.chomp) != ""
          k, v = h.split(": ", 2)
          headers[k.downcase] = v
        end
        raw = headers["content-length"] ? io.read(headers["content-length"].to_i) : nil
        body = raw && Zlib.gunzip(raw).force_encoding("UTF-8")
        line = line.chomp.delete_suffix(" HTTP/1.1").sub(Push::PATH, "")
        @seen << Seen.new(line, headers, raw, body)
        sleep delay if delay
        status, extra, answer = @fail.empty? ? [200, {}, reply(line)] : @fail.pop
        io.write("HTTP/1.1 #{status} Whatever\r\nContent-Length: #{answer.bytesize}\r\n" \
                 "#{extra.map { |k, v| "#{k}: #{v}\r\n" }.join}\r\n#{answer}")
      end
    rescue IOError, SystemCallError
      nil
    ensure
      io.close
    end

    def reply(line)
      return %({"settings":[["requests.skip","[\\"/health\\"]"]]}) if line.include?("/settings")
      %({"written":1,"rejected":0})
    end
  end

  def setup
    @server = Server.new
    @log = Recorder.new
    @saved_agent = Visionary.instance_variable_get(:@agent)
  end

  def teardown
    @server.close
    Visionary.instance_variable_set(:@agent, @saved_agent)
    Visionary::RequestContext.current = nil
  end

  def url(query = "") = "visionary://vis_secret@127.0.0.1:#{@server.port}#{query}"

  def store = @store ||= Push.new(url, @log)

  def rows_sql(table, cols, n)
    one = "(#{(['?'] * cols.size).join(', ')})"
    "INSERT INTO #{table} (#{cols.join(', ')}) VALUES #{([one] * n).join(', ')}"
  end

  def error
    yield
    flunk "no error"
  rescue Push::Error => e
    e
  end

  def test_url
    {
      "visionary://vis_k@vis.example.com" => "https://vis.example.com/api/ingest/push",
      "visionary://vis_k@vis.example.com:8443/base/" => "https://vis.example.com:8443/base/api/ingest/push",
      "visionary://vis_k@localhost:8090?environment=stage" => "http://localhost:8090/api/ingest/push",
      "visionary://vis_k@app.localhost" => "http://app.localhost/api/ingest/push",
      "visionary://vis_k@127.0.0.1:8090" => "http://127.0.0.1:8090/api/ingest/push",
      "visionary://vis_k@[::1]:8090" => "http://[::1]:8090/api/ingest/push",
      "visionary://vis_k@visionary:8090?tls=off" => "http://visionary:8090/api/ingest/push",
      "visionary://vis_k@localhost:8090?tls=on" => "https://localhost:8090/api/ingest/push",
      "VISIONARY://vis_k@localhost.example.com?environment=eu&unknown=yes" => "https://localhost.example.com/api/ingest/push"
    }.each do |raw, want|
      s = Push.new(raw)
      assert_equal want, s.base, raw
      assert_equal "vis_k", s.instance_variable_get(:@key)
    end
    assert_equal "stage", Push.new("visionary://k@h?environment=stage").environment
    assert_nil Push.new("visionary://k@h?environment=").environment
  end

  def test_invalid_urls_never_show_the_key
    ["visionary://", "visionary://host", "visionary://vis_secret@", "visionary://vis_secret@h:port",
     "visionary://vis_secret@h?tls=maybe", "visionary:vis_secret@h", "'visionary://vis_secret@h'",
     "visionary://vis_secret@h ost", "visionary://vis_secret@h?environment=%zz", "visionary://vis_secret@é"].each do |raw|
      cfg = Visionary::Config.new.tap { |c| c.database_url = raw }
      e = assert_raises(Visionary::Store::ConfigError, raw) { Visionary::Store.open(cfg) }
      refute_match(/vis_secret/, "#{e.full_message} #{e.cause&.message}", raw)

      cfg.logger = Recorder.new
      cfg.environment = "production"
      refute Visionary::Agent.new(cfg).enabled?
      assert_equal 1, cfg.logger.lines.size
      refute_match(/vis_secret/, cfg.logger.lines[0])
    end
    refute_match(/vis_secret/, store.inspect)
  end

  def test_batch
    store.batch([
                  [rows_sql("spans", %w[a b], 2), ["x", 1, nil, 2.5]],
                  [rows_sql("errors", %w[a], 3), [Float::NAN, Float::INFINITY, "caf\xC3\xA9\xFF".b]]
                ])
    assert_equal ['{"tables":[{"table":"spans","columns":["a","b"],"rows":[["x",1],[null,2.5]]},' \
                  "{\"table\":\"errors\",\"columns\":[\"a\"],\"rows\":[[null],[null],[\"café\uFFFD\"]]}]}"], @server.bodies
    seen = @server.seen[0]
    assert_equal "POST /rows", seen.line
    assert_equal ["Bearer vis_secret", "application/json", "gzip"],
                 seen.headers.values_at("authorization", "content-type", "content-encoding")
    assert_raises(ArgumentError) { store.batch([["DELETE FROM spans", []]]) }
  end

  def test_large_batches_are_split_and_a_retry_repeats_the_bytes
    big = "a" * (1500 << 10)
    stmts = [[rows_sql("app_logs", %w[m], 6), [big, big, big, big, big, big * 3]]]
    2.times { store.batch(stmts) }
    bodies = @server.bodies
    assert_equal 8, bodies.size
    assert_equal bodies[0, 4], bodies[4, 4]
    assert_equal [2, 2, 1, 1], bodies[0, 4].map { |b| JSON.parse(b)["tables"].sum { |t| t["rows"].size } }
    bodies[0, 3].each { |b| assert_operator b.bytesize, :<=, Push::MAX_JSON }
  end

  def test_settings_reads
    assert_equal [["requests.skip", '["/health"]']], store.rows(Visionary::SkipList::SETTINGS_SQL)
    assert_equal [['["/health"]']], store.rows(Visionary::RateLimit::Poller::VERSION_SQL)
    [Visionary::Logs::SETTINGS_SQL, Visionary::Profiler::SETTINGS_SQL, Visionary::System::Recorder::SETTING_SQL,
     Visionary::RateLimit::Poller::CONFIG_SQL].each { |sql| store.rows(sql) }
    assert_equal ["GET /settings?prefix=requests.", "GET /settings?name=ratelimit.version", "GET /settings?prefix=logs.",
                  "GET /settings?prefix=profile.", "GET /settings?name=config.sdk_system_metrics",
                  "GET /settings?name=ratelimit.config"], @server.seen.map(&:line)
    assert_raises(ArgumentError) { store.rows("SELECT * FROM spans") }
  end

  def test_schema_and_retention_do_nothing
    schemas = Visionary::Schemas.new(store, @log)
    Visionary::Schema::GROUPS.each_key { |g| assert schemas.ensure(g) }
    schemas.upgrade("profiles")
    assert_equal 0, Visionary::Retention.new(store, @log, { "spans" => 1 }).purge("spans", 1)
    assert_empty @server.seen
    assert_empty @log.lines
  end

  def test_failures
    @server.fail << [401, {}, '{"error":"revoked"}'] << [301, { "Location" => "http://127.0.0.1:1/" }, ""] <<
      [429, { "Retry-After" => "5" }, "{}"] << [200, {}, "<html>"]
    stmts = [[rows_sql("spans", %w[a], 1), ["x"]]]
    e = error { store.batch(stmts) }
    assert_equal "visionary push: status 401: revoked", e.message
    assert_match(/redirects/, error { store.batch(stmts) }.message)
    assert_equal 5, error { store.batch(stmts) }.retry_after
    refute error { store.batch(stmts) }.retryable?
    assert_equal 4, @server.seen.size
    assert_equal 1, @server.connections, "kept alive through error answers"

    @server.close
    gone = Push.new("visionary://vis_secret@127.0.0.1:#{@server.port}")
    e = error { gone.batch(stmts) }
    assert e.retryable?
    refute_match(/vis_secret|visionary:/, e.message)
  end

  def test_retry_wait
    wait = ->(status, attempt = 1, after: 0, elapsed: 0) { store.retry_wait(Push::Error.new("x", status: status, retry_after: after), attempt, elapsed) }
    [400, 401, 413, 301, 404].each { |s| assert_nil wait.(s), s }
    [429, 408, 500, 502, 503, nil].each { |s| assert_equal 1, wait.(s), s.inspect }
    assert_equal [1, 2, 4, 8, 10, 10], (1..6).map { |n| wait.(nil, n) }
    assert_equal 5, wait.(429, after: 5)
    assert_equal 30, wait.(503, after: 900)
    assert_nil wait.(nil, 5, elapsed: 51)
    assert_nil store.retry_wait(ArgumentError.new("not an insert"), 1)
  end

  def test_the_writer_retries_a_pushing_store_longer
    w = Visionary::Writer.new(Visionary::Config.new, store, Visionary::Schemas.new(store, @log), @log)
    assert_equal Visionary::Writer::SQL_BATCH, w.instance_variable_get(:@batch_size)
    waits = []
    w.define_singleton_method(:sleep) { |s| waits << s }
    release = [:release, ["2026-01-01T00:00:00.000Z", "svc", "stage", "i", "v1", "ruby", "1", "r"]]
    4.times { @server.fail << [503, {}, "{}"] }
    w.send(:commit, [release])
    assert_equal [1, 2, 4, 8], waits
    assert_equal 1, @server.seen.map(&:body).uniq.size

    waits.clear
    @server.fail << [401, {}, '{"error":"revoked"}']
    w.send(:commit, [release])
    assert_empty waits
    assert_equal [1, 1], [w.stats.written, w.stats.dropped]
  end

  def test_rejected_rows_are_reported_once
    3.times { @server.fail << [200, {}, '{"written":0,"rejected":2}'] }
    3.times { store.batch([[rows_sql("spans", %w[a], 1), ["x"]]]) }
    assert_equal 1, @log.lines.grep(/warn .*did not take every row/).size
  end

  def test_parallel_batches_and_connection_reuse
    assert_equal 4, store.parallel
    @server.delay = 0.02
    threads = Array.new(4) do |t|
      Thread.new { 10.times { |i| store.batch([[rows_sql("spans", %w[a], 1), ["#{t}-#{i}"]]]) } }
    end
    threads.each(&:join)
    assert_equal 40, @server.bodies.uniq.size
    assert_operator @server.connections, :<=, 4
    store.close
    assert_empty store.instance_variable_get(:@idle)
  end

  def test_after_fork_leaves_the_parents_connections_alone
    store.batch([[rows_sql("spans", %w[a], 1), ["x"]]])
    parent = store.instance_variable_get(:@idle).first
    store.after_fork
    store.batch([[rows_sql("spans", %w[a], 1), ["y"]]])
    assert parent.started?
    assert_equal 2, @server.connections
    parent.finish
  end

  def test_agent
    cfg = Visionary::Config.from_env("VISIONARY_DATABASE_URL" => url("?environment=Stage"),
                                     "VISIONARY_ENVIRONMENT" => "production", "VISIONARY_SPAN_THRESHOLD_MS" => "0")
    cfg.logger = @log
    cfg.system_metrics = cfg.packages = cfg.metrics = false
    agent = Visionary::Agent.new(cfg)
    assert_equal "stage", cfg.environment, "the URL's environment wins"
    Visionary.instance_variable_set(:@agent, agent.start)
    # Not one of the SDK's own threads: the hook must still leave the call out
    agent.instance_variable_get(:@store).rows(Visionary::SkipList::SETTINGS_SQL)

    app = ->(_env) { [201, {}, ["ok"]] }
    env = { "REQUEST_METHOD" => "GET", "PATH_INFO" => "/things", "QUERY_STRING" => "" }
    _, _, body = Visionary::Middleware.new(app, agent).call(env)
    body.close if body.respond_to?(:close)
    agent.close(20)

    assert_equal Visionary::WriterStats.new(queued: 0, written: 1, dropped: 0), agent.writer_stats
    tables = @server.bodies.flat_map { |b| JSON.parse(b)["tables"] }
    assert_equal ["api_logs"], tables.map { |t| t["table"] }
    row = tables[0]["columns"].zip(tables[0]["rows"][0]).to_h
    assert_equal ["/things", "stage", 201], row.values_at("path", "environment", "status")
    refute(@server.seen.any? { |s| s.headers.key?("traceparent") })
    refute_match(/vis_secret/, @log.lines.join)
  end

  def test_an_invalid_environment_in_the_url_counts_as_missing
    cfg = Visionary::Config.new
    cfg.database_url = url("?environment=pre%20prod")
    cfg.environment = "production"
    cfg.logger = @log
    refute Visionary::Agent.new(cfg).enabled?
    assert_match(/no environment set/, @log.lines.join)
  end
end
