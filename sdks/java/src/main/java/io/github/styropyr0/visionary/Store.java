package io.github.styropyr0.visionary;

import java.time.Duration;
import java.util.List;
import java.util.Map;

/** Where rows go. Implementations are called from Visionary's background threads only. */
interface Store {

    /**
     * Creates the table and its indexes if they don't exist and adds the columns an older
     * one lacks. A table the server owns is never created, only given its columns once it exists.
     */
    void createSchema(Table table) throws Exception;

    /**
     * Inserts the rows of several tables as one unit: one transaction of
     * multi-row INSERTs (SQL) or batch calls of at most 50 statements (D1).
     * Tables are written in map order and it may be called from several threads
     */
    void insert(Map<Table, List<Object[]>> rows) throws Exception;

    /** As above; a store that retries for long stops at {@code deadline}, a {@link System#nanoTime} value. */
    default void insert(Map<Table, List<Object[]>> rows, long deadline) throws Exception {
        insert(rows);
    }

    /** How long to wait before attempt {@code attempt + 1} of a failed batch, null to drop it: 3 attempts in total. */
    default Duration retryDelay(Exception e, int attempt, long deadline) {
        return attempt < 3 ? Duration.ofSeconds(attempt) : null;
    }

    int D1_BATCH_SIZE = 50;

    /** Entries per writer batch, 50 for D1 where every row is its own statement */
    default int batchSize() {
        return D1_BATCH_SIZE;
    }

    /** How many batches may be written at once, each on its own connection */
    default int parallelWrites() {
        return 1;
    }

    default void insert(Table table, List<Object[]> rows) throws Exception {
        insert(Map.of(table, rows));
    }

    /** Runs a read-only query without parameters and returns its rows as text (null stays null). */
    List<String[]> select(String sql) throws Exception;

    /** Runs one chunk of the retention delete and returns the number of rows removed. */
    long purgeChunk(Table table, String cutoff) throws Exception;

    /** Short description for logs, without credentials. */
    String describe();

    void close();
}
