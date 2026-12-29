package io.github.styropyr0.visionary;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.nio.file.Files;
import java.nio.file.Path;
import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.Statement;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;

import javax.sql.DataSource;

import ch.qos.logback.classic.Logger;
import ch.qos.logback.classic.spi.ILoggingEvent;
import ch.qos.logback.core.read.ListAppender;
import com.fasterxml.jackson.databind.ObjectMapper;

import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.support.StaticListableBeanFactory;
import org.springframework.core.env.MapPropertySource;
import org.springframework.core.env.StandardEnvironment;

/** The required environment: its name, what happens without it, and the column on every table */
class EnvironmentTest {

    private static final List<Table> ALL = List.of(Table.API_LOGS, Table.SPANS, Table.ERRORS, Table.RELEASES,
            Table.APP_PACKAGES, Table.SYSTEM_METRICS, Table.APP_LOGS, Table.METRICS, Table.PROFILES,
            Table.RATE_LIMIT_EVENTS);

    @TempDir
    Path dir;

    private static StandardEnvironment env(Map<String, Object> values) {
        StandardEnvironment env = new StandardEnvironment();
        env.getPropertySources().addFirst(new MapPropertySource("t", values));
        return env;
    }

    private String url() {
        return "sqlite:///" + dir.resolve("v.db").toString().replace('\\', '/');
    }

    @Test
    void namesAreTrimmedAndLowercasedButNeverRepaired() {
        assertEquals("production", VisionaryConfig.normalizeEnvironment(" Production "));
        assertEquals("stage", VisionaryConfig.normalizeEnvironment("stage"));
        assertEquals("pre-prod_2.eu", VisionaryConfig.normalizeEnvironment("PRE-prod_2.EU"));
        assertEquals("a".repeat(63), VisionaryConfig.normalizeEnvironment("a".repeat(63)));
        for (String bad : new String[] {null, "", "   ", "pre prod", "-x", ".x", "_x", "a".repeat(64), "prod/eu", "prodé"}) {
            assertEquals("", VisionaryConfig.normalizeEnvironment(bad), String.valueOf(bad));
        }

        VisionaryConfig cfg = VisionaryConfig.from(env(Map.of("VISIONARY_ENVIRONMENT", " Stage ")));
        assertEquals("stage", cfg.environment());
        assertTrue(cfg.environmentConfigured());
        assertEquals("stage", Origin.of(cfg).environment());
        assertFalse(VisionaryConfig.from(env(Map.of("VISIONARY_ENVIRONMENT", "pre prod"))).environmentConfigured());
        // Spring's active profile is not an environment.
        assertFalse(VisionaryConfig.from(env(Map.of("spring.profiles.active", "production"))).environmentConfigured());
    }

    private static VisionaryAgent agent(StandardEnvironment env) {
        StaticListableBeanFactory beans = new StaticListableBeanFactory();
        return new VisionaryAutoConfiguration().visionaryAgent(env, beans.getBeanProvider(DataSource.class),
                beans.getBeanProvider(VisionaryUserLookup.class), beans);
    }

    @Test
    void withoutOneCollectionIsOffAndSaysSoOnce() throws Exception {
        Logger logger = (Logger) LoggerFactory.getLogger(VisionaryAutoConfiguration.class);
        ListAppender<ILoggingEvent> seen = new ListAppender<>();
        seen.start();
        logger.addAppender(seen);
        try {
            for (String value : new String[] {"", "pre prod"}) {
                seen.list.clear();
                VisionaryAgent off = agent(env(Map.of("VISIONARY_DATABASE_URL", url(), "VISIONARY_ENVIRONMENT", value)));
                assertFalse(off.enabled());
                assertNull(off.store());
                assertNull(off.requests());
                assertNull(off.logs());
                off.start();
                assertFalse(off.isRunning());
                off.destroy();
                assertEquals(1, seen.list.size());
                assertEquals("visionary: no environment set (set VISIONARY_ENVIRONMENT, for example production or stage: "
                        + "lowercase letters, digits, dots, dashes and underscores, 63 characters at most); "
                        + "collection is off", seen.list.get(0).getFormattedMessage());
            }
            assertFalse(Files.exists(dir.resolve("v.db")), "nothing is created");

            // The database comes first: with neither, only that is reported.
            seen.list.clear();
            assertFalse(agent(env(Map.of())).enabled());
            assertEquals(1, seen.list.size());
            assertTrue(seen.list.get(0).getFormattedMessage().startsWith("visionary: no database configured"));

            seen.list.clear();
            VisionaryAgent on = agent(env(Map.of("VISIONARY_DATABASE_URL", url(), "VISIONARY_ENVIRONMENT", "Stage")));
            assertTrue(on.enabled());
            assertEquals("stage", on.origin().environment());
            assertTrue(seen.list.isEmpty());
            on.destroy();
        } finally {
            logger.detachAppender(seen);
        }
    }

    @Test
    void everyTableHasTheColumnAfterService() {
        for (Table t : ALL) {
            int at = t.columns.indexOf("environment");
            assertTrue(at > 0, t.name);
            assertEquals(Table.Type.TEXT, t.typeOf("environment"));
            assertTrue(t.addedColumns.contains("environment"), t.name);
            // spans got service at its start and gains environment at its end, with the other added columns
            assertEquals(t == Table.SPANS ? "row_count" : "service", t.columns.get(at - 1), t.name);
            for (Dialect d : new Dialect[] {Dialect.SQLITE, Dialect.POSTGRES, Dialect.MYSQL}) {
                if (t.schemaName != null) {
                    String ddl = String.join(";", d.schema(t.schemaName));
                    String type = d == Dialect.MYSQL ? "VARCHAR\\(64\\)" : "TEXT";
                    assertTrue(ddl.matches("(?s).*CREATE TABLE IF NOT EXISTS " + t.name + " \\((?:(?!CREATE).)*"
                            + "\\bservice\\s+\\S+,\\s+environment\\s+" + type + ",.*"), d + " " + t.name);
                }
            }
        }
        assertEquals(List.of("ALTER TABLE errors ADD COLUMN environment TEXT"),
                Dialect.POSTGRES.missingColumns(Table.ERRORS, List.of("id", "SERVICE")));
        assertEquals(List.of("ALTER TABLE profiles ADD COLUMN environment VARCHAR(64)"),
                Dialect.MYSQL.missingColumns(Table.PROFILES, List.of("id", "service")));
        assertEquals(List.of(), Dialect.MYSQL.missingColumns(Table.PROFILES, List.of("id", "Environment")));
        assertEquals(List.of(), Dialect.SQLITE.missingColumns(Table.RATE_LIMIT_EVENTS, List.of()), "no table yet");
    }

    private Store store() {
        return StoreFactory.create(VisionaryConfig.from(env(Map.of("VISIONARY_DATABASE_URL", url()))), null,
                new ObjectMapper(), getClass().getClassLoader());
    }

    private static List<String> columns(Store store, Table t) throws Exception {
        List<String> out = new ArrayList<>();
        for (String[] row : store.select(Dialect.SQLITE.columnsQuery(t.name))) {
            out.add(row[0]);
        }
        return out;
    }

    @Test
    void olderTablesGainTheColumnAndTheServersAreNeverCreated() throws Exception {
        // The tables as the previous release made them, and the server's profiles.
        try (Connection c = DriverManager.getConnection("jdbc:sqlite:" + dir.resolve("v.db"));
                Statement st = c.createStatement()) {
            for (String schema : Set.of("requests", "telemetry", "system", "logs", "metrics")) {
                for (String sql : Dialect.SQLITE.schema(schema)) {
                    st.execute(sql.replaceAll("\\s+environment\\s+TEXT,", ""));
                }
            }
            st.execute("CREATE TABLE profiles (id INTEGER PRIMARY KEY AUTOINCREMENT, created_at TEXT NOT NULL, "
                    + "service TEXT, instance TEXT NOT NULL, version TEXT, sdk TEXT, duration_ms REAL, "
                    + "samples INTEGER, routes TEXT, folded TEXT)");
            st.execute("INSERT INTO errors (created_at, service, instance, type, fingerprint) "
                    + "VALUES ('2026-01-01T00:00:00.000Z', 'api', 'i', 'T', 'f')");
        }
        Store store = store();
        try {
            for (Table t : ALL) {
                if (t != Table.RATE_LIMIT_EVENTS) {
                    assertFalse(columns(store, t).contains("environment"), t.name);
                }
            }
            for (int pass = 0; pass < 2; pass++) {
                for (Table t : ALL) {
                    store.createSchema(t);
                }
            }
            for (Table t : ALL) {
                if (t == Table.RATE_LIMIT_EVENTS) {
                    assertEquals(List.of(), columns(store, t), "not created by the SDK");
                } else {
                    assertEquals(1, columns(store, t).stream().filter("environment"::equals).count(), t.name);
                }
            }
            assertNull(store.select("SELECT environment FROM errors").get(0)[0], "old rows keep NULL");

            Origin origin = new Origin("api", "stage", "v1", "i", "Java", null);
            store.insert(Table.PROFILES, List.<Object[]>of(new Object[] {
                "2026-01-01T00:00:00.000Z", "api", origin.environment(), "i", "v1", "java", 1.0, 1L, "{}", "x 1\n"}));
            assertEquals("stage", store.select("SELECT environment FROM profiles").get(0)[0]);
        } finally {
            store.close();
        }
    }

    @Test
    void everyRowCarriesIt() throws Exception {
        Store store = store();
        Origin origin = new Origin("api", "stage", "v1", "host-1", "Java 21", "1.0");
        try {
            RequestWriter writer = new RequestWriter(VisionaryConfig.from(new StandardEnvironment()), origin, store,
                    new ObjectMapper(), null);
            Telemetry telemetry = new Telemetry(true, true, 0, 100, writer::enqueue);
            telemetry.activate();
            try {
                writer.start(); // the release row
                writer.log(new RequestEntry("r1", Instant.now(), "GET", "/x", "/x", null, 200, 1.5, null, null, null,
                        null, Map.of(), null, null, false, 0, null, null, false, 0, null, null, null, null));
                writer.enqueue(ErrorEntry.of(new IllegalStateException("boom"), true));
                Visionary.span("db", "SELECT 1").close();
            } finally {
                telemetry.deactivate();
                writer.close(Duration.ofSeconds(10));
            }

            LogWriter logs = new LogWriter(store, origin, Set.of(), null);
            logs.enqueue(new LogRecord(Instant.now(), LogRules.INFO, null, "line"));
            logs.start();
            logs.close(Duration.ofSeconds(10));

            SystemSampler system = new SystemSampler(store, origin, Duration.ofSeconds(15), new HttpCounters(), null);
            system.tick();
            system.close(Duration.ofSeconds(10));

            store.createSchema(Table.METRICS);
            MetricsWriter metrics = new MetricsWriter(store, origin, new Metrics(), Duration.ofHours(1), 0);
            store.insert(Table.METRICS, List.<Object[]>of(metrics.row(new Metrics.Row(Instant.now(), "orders",
                    "counter", null, "{}", "s", 1.0, null, null, null, null, null))));

            store.createSchema(Table.APP_PACKAGES);
            store.insert(Table.APP_PACKAGES, new InstalledPackages(store, origin)
                    .rows(List.<String[]>of(new String[] {"g:a", "1.0"}), Instant.now()));

            Map<String, String> got = new HashMap<>();
            for (Table t : List.of(Table.API_LOGS, Table.SPANS, Table.ERRORS, Table.RELEASES, Table.APP_LOGS,
                    Table.SYSTEM_METRICS, Table.METRICS, Table.APP_PACKAGES)) {
                List<String[]> rows = store.select("SELECT COUNT(*), COUNT(environment), MIN(environment), "
                        + "MAX(environment), MIN(service) FROM " + t.name);
                got.put(t.name, String.join(",", rows.get(0)));
            }
            for (Map.Entry<String, String> e : got.entrySet()) {
                assertEquals("1,1,stage,stage,api", e.getValue(), e.getKey());
            }
        } finally {
            store.close();
        }
    }
}
