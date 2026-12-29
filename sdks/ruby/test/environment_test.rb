# frozen_string_literal: true

require "minitest/autorun"
require "tmpdir"
require "fileutils"
require "sqlite3"
require "visionary"

class EnvironmentTest < Minitest::Test
  class Recorder
    attr_reader :warnings

    def initialize = @warnings = []
    def warn(msg = nil) = @warnings << msg
    %i[debug info error].each { |m| define_method(m) { |_msg = nil| nil } }
  end

  SERVER_TABLES = {
    "profiles" => "CREATE TABLE profiles (id INTEGER PRIMARY KEY, created_at TEXT, service TEXT, instance TEXT, " \
                  "version TEXT, sdk TEXT, duration_ms REAL, samples INTEGER, routes TEXT, folded TEXT)",
    "rate_limit_events" => "CREATE TABLE rate_limit_events (id INTEGER PRIMARY KEY, created_at TEXT, service TEXT, " \
                           "instance TEXT, rule_id TEXT, rule_name TEXT, outcome TEXT, key_value TEXT, ip TEXT, " \
                           "country TEXT, method TEXT, path TEXT, user_id TEXT, hits INTEGER)"
  }.freeze

  def setup
    @saved_agent = Visionary.instance_variable_get(:@agent)
  end

  def teardown
    Visionary.instance_variable_set(:@agent, @saved_agent)
    Visionary::RequestContext.current = nil
  end

  # Not Dir.mktmpdir with a block since Windows may still hold the file when it ends
  def tmp
    dir = Dir.mktmpdir
    yield dir
  ensure
    FileUtils.rm_rf(dir)
  end

  def config(dir, environment)
    Visionary::Config.new.tap do |c|
      c.database_url = "sqlite://#{dir}/e.db"
      c.environment = environment
      c.logger = Recorder.new
    end
  end

  def columns(db, table) = db.execute("SELECT name FROM pragma_table_info('#{table}')").flatten

  def test_normalize
    n = ->(v) { Visionary::Config.normalize_environment(v) }
    assert_equal "production", n.(" Production ")
    assert_equal "stage.eu_1-b", n.("stage.eu_1-b")
    assert_equal "a" * 63, n.("A" * 63)
    [nil, "", "  ", "pre prod", "-x", ".x", "a" * 64, "prod\nx", "prod/eu", "prodé"].each do |bad|
      assert_nil n.(bad), bad.inspect
    end
  end

  def test_from_env_reads_only_its_own_variable
    assert_equal "stage", Visionary::Config.from_env("VISIONARY_ENVIRONMENT" => " stage ").environment
    assert_nil Visionary::Config.from_env("RAILS_ENV" => "production", "RACK_ENV" => "production").environment
    assert_nil Visionary::Config.new.environment
  end

  def test_missing_or_invalid_turns_collection_off
    [nil, "pre prod"].each do |environment|
      tmp do |dir|
        cfg = config(dir, environment)
        agent = Visionary::Agent.new(cfg)
        assert_equal 1, cfg.logger.warnings.size
        assert_match(/VISIONARY_ENVIRONMENT.*production or stage.*collection is off/, cfg.logger.warnings[0])
        refute agent.enabled?
        before = Thread.list.size
        assert_same agent, agent.start
        assert_equal before, Thread.list.size
        assert_nil agent.enqueue([:release, []])
        assert_nil agent.telemetry
        assert_nil agent.rate_limiter
        refute agent.log_path?("/x")
        assert_equal Visionary::WriterStats.new(queued: 0, written: 0, dropped: 0), agent.writer_stats
        agent.after_fork
        agent.close(1)
        if File.exist?("#{dir}/e.db")
          db = SQLite3::Database.new("#{dir}/e.db")
          assert_empty db.execute("SELECT name FROM sqlite_master")
          db.close
        end
      end
    end
  end

  def test_the_app_is_served_without_an_environment
    tmp do |dir|
      agent = Visionary::Agent.new(config(dir, nil))
      Visionary.instance_variable_set(:@agent, agent)
      env = { "REQUEST_METHOD" => "GET", "PATH_INFO" => "/x", "QUERY_STRING" => "" }
      status, = Visionary::Middleware.new(->(_e) { [200, {}, ["ok"]] }, agent).call(env)
      assert_equal 200, status
      Visionary.span("job") { nil }
      Visionary.counter("env_test_noop").add(1)
    end
  end

  def test_the_database_is_reported_first
    cfg = Visionary::Config.new.tap { |c| c.logger = Recorder.new }
    refute Visionary::Agent.new(cfg).enabled?
    assert_equal 1, cfg.logger.warnings.size
    assert_match(/no database configured/, cfg.logger.warnings[0])
    refute_match(/VISIONARY_ENVIRONMENT/, cfg.logger.warnings[0])
  end

  def test_every_table_has_it_after_service
    tables = Visionary::Schema::TABLES
    assert_equal %w[api_logs app_logs app_packages errors metrics profiles rate_limit_events releases spans
                    system_metrics], tables.keys.sort
    (tables.keys - %w[spans]).each do |t|
      cols = tables[t]
      assert_equal cols.index("service") + 1, cols.index("environment"), t
    end
    assert_equal "environment", tables["spans"][Visionary::Schema::SPAN_COLUMNS.size], "first of the added columns"
    %w[sqlite postgres mysql].each do |dialect|
      type = dialect == "mysql" ? "VARCHAR(64)" : "TEXT"
      Visionary::Schema::GROUPS.each_key do |group|
        Visionary::Schema.statements(dialect, group).grep(/CREATE TABLE/).each do |stmt|
          assert_match(/^\s+service\s+\S+,\r?\n\s+environment\s+#{Regexp.escape(type)},/, stmt, "#{dialect} #{group}")
        end
      end
      assert_equal ["ALTER TABLE errors ADD COLUMN environment #{type}"],
                   Visionary::Schema.missing_columns(dialect, "errors", Visionary::Schema::ADDED_COLUMNS["errors"], %w[id])
    end
  end

  def test_every_row_written_carries_it
    tmp do |dir|
      path = "#{dir}/e.db"
      db = SQLite3::Database.new(path)
      SERVER_TABLES.each_value { |ddl| db.execute(ddl) }
      db.execute("CREATE TABLE visionary_settings (name TEXT PRIMARY KEY, value TEXT)")
      rules = { rules: [{ id: "b", name: "B", action: "block", mode: "monitor" }] }
      db.execute("INSERT INTO visionary_settings VALUES ('ratelimit.version', '1'), ('ratelimit.config', ?)",
                 [JSON.generate(rules)])
      db.close

      cfg = config(dir, " Stage ")
      cfg.service = "api"
      cfg.version = "v1"
      cfg.capture_bodies = false
      cfg.span_threshold_ms = 0
      cfg.system_interval = 0.05
      agent = Visionary::Agent.new(cfg).start
      assert_empty cfg.logger.warnings
      assert_equal "stage", cfg.environment
      Visionary.instance_variable_set(:@agent, agent)

      50.times { agent.rate_limiter.active? ? break : sleep(0.1) }
      app = lambda do |_env|
        Visionary.span("work") { nil }
        Visionary.capture_exception(RuntimeError.new("boom"))
        Visionary.logger.warn("careful")
        [200, {}, ["ok"]]
      end
      env = { "REQUEST_METHOD" => "GET", "PATH_INFO" => "/x", "QUERY_STRING" => "", "REMOTE_ADDR" => "203.0.113.9" }
      _, _, body = Visionary::Middleware.new(app, agent).call(env)
      body.close if body.respond_to?(:close)
      Visionary.counter("env_test_orders").add(1)
      agent.instance_variable_get(:@packages).report
      agent.enqueue([:profile, ["2026-01-01T00:00:00.000Z", "api", "stage", "i", "v1", "ruby", 1.0, 1, "{}", "a 1"]])
      sleep 0.3
      agent.close(10)

      db = SQLite3::Database.new(path)
      Visionary::Schema::TABLES.each_key do |t|
        assert_equal [["stage"]], db.execute("SELECT DISTINCT environment FROM #{t}"), t
      end
      db.close
    end
  end

  def test_old_tables_gain_the_column
    tmp do |dir|
      path = "#{dir}/e.db"
      db = SQLite3::Database.new(path)
      Visionary::Schema::GROUPS.each_key do |group|
        Visionary::Schema.statements("sqlite", group).each do |stmt|
          db.execute(stmt.gsub(/^\s+environment\s+TEXT,\r?\n/, ""))
        end
      end
      db.execute(SERVER_TABLES["profiles"])
      db.execute("INSERT INTO errors (created_at, service, instance, type, fingerprint) VALUES ('t', 'api', 'i', 'E', 'f')")
      Visionary::Schema::TABLES.each_key { |t| refute_includes columns(db, t), "environment", t unless t == "rate_limit_events" }
      db.close

      store = Visionary::Store.open_url("sqlite://#{path}")
      2.times do
        schemas = Visionary::Schemas.new(store, Recorder.new)
        Visionary::Schema::GROUPS.each_key { |group| assert schemas.ensure(group), group }
        SERVER_TABLES.each_key { |t| schemas.upgrade(t) }
      end
      store.close

      db = SQLite3::Database.new(path)
      (Visionary::Schema::TABLES.keys - %w[rate_limit_events]).each { |t| assert_includes columns(db, t), "environment", t }
      assert_empty columns(db, "rate_limit_events"), "the server's table is not created"
      assert_equal [["api", nil]], db.execute("SELECT service, environment FROM errors")
      db.close
    end
  end
end
