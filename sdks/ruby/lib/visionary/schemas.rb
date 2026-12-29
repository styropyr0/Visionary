# frozen_string_literal: true

module Visionary
  # Creates tables on first use and retries on later writes until it works,
  # so a database that is down at startup doesn't leave tables missing.
  # Older tables gain the columns added since (ALTER TABLE ... ADD COLUMN).
  class Schemas
    def initialize(store, logger)
      @store = store
      @logger = logger
      @ready = {}
      @reported = {}
      @mutex = Mutex.new
    end

    # A fork can happen while a parent thread holds the lock.
    def after_fork
      @mutex = Mutex.new
    end

    def ensure(group)
      @mutex.synchronize do
        return true if @ready[group]
        attempt(group)
        @ready[group] = true
      rescue StandardError => e
        unless @reported[group]
          @reported[group] = true
          @logger.error("visionary: create #{group} tables failed (will retry): #{e.message}")
        end
        false
      end
    end

    # Adds the columns a table of the Visionary server lacks, once it exists.
    # Tried once: a failure is logged and the rows then fail as they would
    # without the table.
    def upgrade(table)
      @mutex.synchronize do
        return if @ready[table]
        @ready[table] = true
        add_columns(table, Schema::ADDED_COLUMNS.fetch(table))
      rescue StandardError => e
        @logger.error("visionary: add #{table} columns failed: #{e.message}")
      end
    end

    private

    # CREATE ... IF NOT EXISTS is not race-safe in PostgreSQL: when several
    # processes start at once, one may fail while another creates the table.
    def attempt(group)
      tries = 0
      begin
        create(group)
      rescue StandardError
        raise if (tries += 1) >= 3
        sleep(0.25 * tries)
        retry
      end
    end

    def create(group)
      dialect = @store.dialect
      @store.exec_script(Schema.statements(dialect, group))
      g = Schema::GROUPS.fetch(group)
      g[:tables].each { |table, added| add_columns(table, added) }
      @store.exec_script([Schema.trace_index(dialect, g[:trace_index])]) if g[:trace_index]
    end

    def add_columns(table, added)
      dialect = @store.dialect
      existing = @store.column_names(Schema.columns_query(dialect, table))
      return if existing.empty? # no such table yet

      Schema.missing_columns(dialect, table, added, existing).each do |stmt|
        @store.exec(stmt)
      rescue StandardError => e
        raise unless Schema.duplicate_column?(e)
      end
    end
  end
end
