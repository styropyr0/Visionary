# frozen_string_literal: true

module Visionary
  # Table definitions shared by every store: the shipped CREATE scripts (copies
  # of sdks/go/schema), column orders and the upgrades for older tables
  # (sdks/go/migrate.go).
  module Schema
    DIR = File.expand_path("schema", __dir__)

    REQUEST_COLUMNS = %w[
      request_id created_at method path route query status duration_ms ip user_agent
      user_id user_handle user_role request_headers request_content_type request_body
      request_body_truncated request_size response_content_type response_body
      response_body_truncated response_size error_code error_key
    ].freeze

    # api_logs columns added after the first release, in insert order.
    ADDED_REQUEST_COLUMNS = [
      %w[service text], %w[environment text], %w[version text], %w[db_count int], %w[db_ms real], %w[http_count int],
      %w[http_ms real], %w[login_account text], %w[trace_id text], %w[span_id text], %w[parent_span_id text]
    ].freeze

    SYSTEM_BASE_COLUMNS = %w[
      created_at instance interval_s
      host_cpu_percent load_1 load_5 load_15
      host_mem_used_mb host_mem_total_mb host_mem_percent
      disk_used_percent disk_free_gb net_rx_kbps net_tx_kbps
      proc_cpu_percent proc_rss_mb proc_threads proc_open_fds
      goroutines heap_alloc_mb heap_inuse_mb heap_objects
      gc_count gc_pause_ms gc_cpu_percent
      db_total_conns db_idle_conns db_acquired_conns db_max_conns
      db_acquires db_empty_acquires db_acquire_wait_ms
      http_requests http_errors http_rps http_in_flight
      uptime_s
    ].freeze

    # system_metrics columns added after the first release, in insert order.
    ADDED_SYSTEM_COLUMNS = [
      %w[cpu_count int], %w[cpu_user_percent real], %w[cpu_system_percent real],
      %w[cpu_iowait_percent real], %w[cpu_steal_percent real],
      %w[host_mem_available_mb real], %w[host_mem_cached_mb real],
      %w[swap_used_mb real], %w[swap_total_mb real],
      %w[disk_total_gb real], %w[disk_inodes_percent real],
      %w[disk_read_kbps real], %w[disk_write_kbps real], %w[disk_read_iops real],
      %w[disk_write_iops real], %w[disk_busy_percent real], %w[disk_await_ms real],
      %w[net_rx_pps real], %w[net_tx_pps real], %w[net_errors int], %w[net_drops int],
      %w[tcp_established int], %w[tcp_retrans int],
      %w[host_procs int], %w[procs_running int], %w[procs_blocked int],
      %w[ctx_switches_ps real], %w[proc_read_kbps real], %w[proc_write_kbps real],
      %w[proc_max_fds int], %w[service text], %w[environment text], %w[version text],
      %w[sdk text], %w[runtime text],
      %w[container_cpu_cores real], %w[container_cpu_limit real],
      %w[container_cpu_throttled_percent real], %w[container_mem_used_mb real],
      %w[container_mem_limit_mb real], %w[container_oom_kills int],
      %w[psi_cpu_some_avg10 real], %w[psi_cpu_some_avg60 real],
      %w[psi_mem_some_avg10 real], %w[psi_mem_some_avg60 real], %w[psi_mem_full_avg10 real],
      %w[psi_io_some_avg10 real], %w[psi_io_some_avg60 real], %w[psi_io_full_avg10 real],
      %w[minor_faults_ps real], %w[major_faults_ps real], %w[swap_in_ps real], %w[swap_out_ps real],
      %w[pages_scanned_ps real], %w[pages_stolen_ps real], %w[host_oom_kills int],
      %w[mem_dirty_mb real], %w[mem_writeback_mb real], %w[mem_slab_mb real],
      %w[mem_shmem_mb real], %w[mem_committed_mb real], %w[mem_commit_limit_mb real],
      %w[container_minor_faults_ps real], %w[container_major_faults_ps real],
      %w[container_mem_high_events int], %w[container_mem_max_events int],
      %w[container_pids int], %w[container_pids_max int],
      %w[container_read_kbps real], %w[container_write_kbps real]
    ].freeze

    SPAN_COLUMNS = %w[
      created_at request_id service instance kind name target detail offset_ms duration_ms status error row_count
    ].freeze

    # Added after the first release, in insert order
    ADDED_SPAN_COLUMNS = [%w[environment text], %w[trace_id text], %w[span_id text], %w[parent_span_id text]].freeze

    ERROR_COLUMNS = %w[
      created_at service environment instance version request_id method route path user_id
      type message stack fingerprint handled runtime
    ].freeze

    RELEASE_COLUMNS = %w[created_at service environment instance version sdk sdk_version runtime].freeze

    PACKAGE_COLUMNS = %w[created_at service environment instance version ecosystem name pkg_version].freeze

    # Created by the Visionary server, never by the SDK.
    PROFILE_COLUMNS = %w[
      created_at service environment instance version sdk duration_ms samples routes folded
    ].freeze

    # Created by the Visionary server too.
    RATE_LIMIT_COLUMNS = %w[
      created_at service environment instance rule_id rule_name outcome key_value ip country method path user_id
      hits
    ].freeze

    LOG_COLUMNS = %w[
      created_at service environment instance version source host container level severity logger
      message attrs request_id trace_id span_id user_id session_id code_file code_line
      code_func size
    ].freeze

    METRIC_COLUMNS = %w[
      created_at service environment instance name kind unit labels series value count sum min max buckets
    ].freeze

    # What the other tables gained after their first release. profiles and
    # rate_limit_events are the server's: they only get columns once they exist.
    ADDED_COLUMNS = %w[errors releases app_packages app_logs metrics profiles rate_limit_events]
                    .to_h { |t| [t, [%w[environment text]]] }.freeze

    TABLES = {
      "api_logs" => REQUEST_COLUMNS + ADDED_REQUEST_COLUMNS.map(&:first),
      "system_metrics" => SYSTEM_BASE_COLUMNS + ADDED_SYSTEM_COLUMNS.map(&:first),
      "spans" => SPAN_COLUMNS + ADDED_SPAN_COLUMNS.map(&:first),
      "errors" => ERROR_COLUMNS,
      "releases" => RELEASE_COLUMNS,
      "app_packages" => PACKAGE_COLUMNS,
      "profiles" => PROFILE_COLUMNS,
      "rate_limit_events" => RATE_LIMIT_COLUMNS,
      "app_logs" => LOG_COLUMNS,
      "metrics" => METRIC_COLUMNS
    }.freeze

    # tables: each table of the script with the columns older copies lack.
    GROUPS = {
      requests: { file: "requests.sql", tables: { "api_logs" => ADDED_REQUEST_COLUMNS }, trace_index: "api_logs" },
      system: { file: "system.sql", tables: { "system_metrics" => ADDED_SYSTEM_COLUMNS } },
      telemetry: {
        file: "telemetry.sql",
        tables: { "spans" => ADDED_SPAN_COLUMNS }.merge(ADDED_COLUMNS.slice("errors", "releases", "app_packages")),
        trace_index: "spans"
      },
      logs: { file: "logs.sql", tables: ADDED_COLUMNS.slice("app_logs") },
      metrics: { file: "metrics.sql", tables: ADDED_COLUMNS.slice("metrics") }
    }.freeze

    PURGE_CHUNK = 5000

    module_function

    def folder(dialect)
      %w[postgres mysql].include?(dialect) ? dialect : "sqlite"
    end

    def statements(dialect, group)
      script = File.read(File.join(DIR, folder(dialect), GROUPS.fetch(group)[:file]), encoding: "UTF-8")
      script.split(";").map(&:strip).reject(&:empty?)
    end

    def columns_query(dialect, table)
      case dialect
      when "postgres"
        "SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = '#{table}'"
      when "mysql"
        "SELECT column_name FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = '#{table}'"
      else
        "SELECT name FROM pragma_table_info('#{table}')"
      end
    end

    def sql_type(dialect, kind, name = nil)
      return "VARCHAR(64)" if name == "environment" && dialect == "mysql" # as in the schema files

      case kind
      when "text" then dialect == "mysql" ? "VARCHAR(255)" : "TEXT"
      when "int" then %w[postgres mysql].include?(dialect) ? "BIGINT" : "INTEGER"
      else { "postgres" => "DOUBLE PRECISION", "mysql" => "DOUBLE" }.fetch(dialect, "REAL")
      end
    end

    # Not in the shipped scripts since older tables only get trace_id on upgrade
    def trace_index(dialect, table)
      ine = dialect == "mysql" ? "" : "IF NOT EXISTS "
      "CREATE INDEX #{ine}idx_#{table}_trace_id ON #{table} (trace_id)"
    end

    # ALTER statements for the added columns missing from existing names.
    def missing_columns(dialect, table, added, existing)
      have = existing.map { |c| c.to_s.downcase }
      added.reject { |name, _| have.include?(name) }
           .map { |name, kind| "ALTER TABLE #{table} ADD COLUMN #{name} #{sql_type(dialect, kind, name)}" }
    end

    # An ALTER that lost a race with another instance.
    def duplicate_column?(error)
      msg = error.message.downcase
      msg.include?("duplicate column") || msg.include?("already exists") || msg.include?("1060")
    end

    # MySQL rejects LIMIT inside IN (subquery) but allows DELETE ... LIMIT;
    # the others are the other way round.
    def purge_sql(dialect, table)
      if dialect == "mysql"
        "DELETE FROM #{table} WHERE created_at < ? ORDER BY id LIMIT #{PURGE_CHUNK}"
      else
        "DELETE FROM #{table} WHERE id IN (SELECT id FROM #{table} WHERE created_at < ? LIMIT #{PURGE_CHUNK})"
      end
    end

    # D1 takes string params only, so there each placeholder becomes
    # NULLIF(?, '') and nulls travel as empty strings.
    def insert_sql(table, string_params, cols = TABLES.fetch(table))
      mark = string_params ? "NULLIF(?, '')" : "?"
      "INSERT INTO #{table} (#{cols.join(', ')}) VALUES (#{([mark] * cols.size).join(', ')})"
    end

    def insert_rows_sql(table, n)
      cols = TABLES.fetch(table)
      row = "(#{(['?'] * cols.size).join(', ')})"
      "INSERT INTO #{table} (#{cols.join(', ')}) VALUES #{([row] * n).join(', ')}"
    end

    # MySQL in strict mode rejects over-long values, which would fail the
    # whole batch, so values are cut to the column size first: characters for
    # VARCHAR(n), bytes for TEXT and MEDIUMTEXT. Read from the shipped schema.
    def mysql_limits
      @mysql_limits ||= begin
        limits = Hash.new { |h, k| h[k] = {} }
        GROUPS.each_value do |g|
          table = nil
          File.foreach(File.join(DIR, "mysql", g[:file]), encoding: "UTF-8") do |line|
            if (m = line.match(/CREATE TABLE IF NOT EXISTS (\w+)/))
              table = m[1]
            elsif table && (m = line.match(/\A\s*(\w+)\s+(VARCHAR\((\d+)\)|MEDIUMTEXT|TEXT)/))
              limits[table][m[1]] = m[3] ? [:chars, m[3].to_i] : [:bytes, m[2] == "TEXT" ? 65_535 : 16_777_215]
            end
          end
        end
        limits.default_proc = nil
        limits.freeze
      end
    end
  end
end
