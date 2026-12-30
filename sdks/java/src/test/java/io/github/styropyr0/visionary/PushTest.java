package io.github.styropyr0.visionary;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.Proxy;
import java.net.ProxySelector;
import java.net.SocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Queue;
import java.util.Set;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.zip.GZIPInputStream;

import javax.sql.DataSource;

import ch.qos.logback.classic.Logger;
import ch.qos.logback.classic.spi.ILoggingEvent;
import ch.qos.logback.core.read.ListAppender;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;

import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.support.StaticListableBeanFactory;
import org.springframework.core.env.MapPropertySource;
import org.springframework.core.env.StandardEnvironment;

/** visionary:// URLs: rows pushed to the server over HTTP */
class PushTest {

    private static final ObjectMapper JSON = new ObjectMapper();
    private static final Origin ORIGIN = new Origin("api", "stage", "v1", "i", "Java", null);

    private final List<String> paths = Collections.synchronizedList(new ArrayList<>());
    private final List<String> bodies = Collections.synchronizedList(new ArrayList<>());
    private final List<String> hosts = Collections.synchronizedList(new ArrayList<>());
    private final Queue<Integer> failRows = new ArrayDeque<>();
    private volatile String auth;
    private volatile String answer = "{\"written\":1,\"rejected\":0}";
    private volatile String retryAfter = "7";
    private ExecutorService threads;
    private HttpServer server;

    @BeforeEach
    void listen() throws IOException {
        threads = Executors.newCachedThreadPool();
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.setExecutor(threads);
        server.createContext("/", this::handle);
        server.start();
    }

    @AfterEach
    void stop() {
        server.stop(0);
        threads.shutdownNow();
    }

    private void handle(HttpExchange ex) throws IOException {
        auth = ex.getRequestHeaders().getFirst("Authorization");
        hosts.add(ex.getRequestHeaders().getFirst("Host"));
        String path = ex.getRequestURI().getRawPath().replace("/api/ingest/push", "");
        String query = ex.getRequestURI().getRawQuery();
        paths.add(ex.getRequestMethod() + " " + path + (query == null ? "" : "?" + query));
        if ("gzip".equals(ex.getRequestHeaders().getFirst("Content-Encoding"))) {
            bodies.add(new String(new GZIPInputStream(ex.getRequestBody()).readAllBytes(), StandardCharsets.UTF_8));
        }
        String out = path.equals("/settings") ? "{\"settings\":[[\"requests.skip\",\"[\\\"/health\\\"]\"]]}" : answer;
        Integer status = null;
        if (path.equals("/rows")) {
            synchronized (failRows) {
                status = failRows.poll();
            }
        }
        if (status != null) {
            out = "{\"error\":\"No\"}";
            ex.getResponseHeaders().set("Location", "/elsewhere");
            ex.getResponseHeaders().set("Retry-After", retryAfter);
        }
        byte[] raw = out.getBytes(StandardCharsets.UTF_8);
        ex.sendResponseHeaders(status == null ? 200 : status, raw.length);
        ex.getResponseBody().write(raw);
        ex.close();
    }

    private String url() {
        return "visionary://vis_k@127.0.0.1:" + server.getAddress().getPort();
    }

    private PushStore store() {
        return new PushStore(url(), JSON);
    }

    private static Object[] release(String service) {
        return new Object[] {"2026-01-01T00:00:00.000Z", service, "stage", "i", null, "java", null, "Java"};
    }

    private static StandardEnvironment env(Map<String, Object> values) {
        StandardEnvironment env = new StandardEnvironment();
        env.getPropertySources().addFirst(new MapPropertySource("t", values));
        return env;
    }

    @Test
    void urls() {
        Map.of(
                "visionary://vis_k@vis.example.com", "https://vis.example.com",
                "visionary://vis_k@vis.example.com:8443/base/", "https://vis.example.com:8443/base",
                "visionary://vis_k@localhost:8090?environment=stage", "http://localhost:8090",
                "visionary://vis_k@app.localhost", "http://app.localhost",
                "visionary://vis_k@127.0.0.1:8090", "http://127.0.0.1:8090",
                "visionary://vis_k@[::1]:8090", "http://[::1]:8090",
                "visionary://vis_k@visionary_web:8090?tls=off", "http://visionary_web:8090",
                "visionary://vis_k@visionary_web:8090", "https://visionary_web:8090",
                "visionary://vis_k@localhost:8090?tls=on", "https://localhost:8090",
                "VISIONARY://vis_k@localhost.example.com?environment=eu&unknown=yes", "https://localhost.example.com")
                .forEach((raw, want) -> {
                    PushUrl u = PushUrl.parse(raw);
                    assertEquals(want + "/api/ingest/push", u.base, raw);
                    assertEquals("vis_k", u.key, raw);
                    new PushStore(raw, JSON);
                });
        for (String raw : List.of("visionary://", "visionary://host", "visionary:/vis_secret@h", "visionary://@h",
                "visionary://vis_secret@", "visionary://vis_secret@h:port", "visionary://vis_secret@h:70000",
                "visionary://vis_secret@[::x]", "visionary://vis_secret%0a@h", "visionary://vis_secret%zz@h",
                "visionary://vis_secret@h/%zz", "visionary://vis_secret@h?tls=maybe", "visonary://vis_secret@h")) {
            VisionaryConfig cfg = VisionaryConfig.from(env(Map.of("VISIONARY_DATABASE_URL", raw)));
            Exception e = assertThrows(IllegalArgumentException.class,
                    () -> StoreFactory.create(cfg, null, JSON, getClass().getClassLoader()), raw);
            for (Throwable t = e; t != null; t = t.getCause()) {
                assertFalse(t.toString().contains("vis_secret"), t.toString());
            }
        }
    }

    @Test
    void theUrlsEnvironmentWins() {
        String url = "visionary://vis_k@h?environment=";
        assertEquals("stage", environment(url + "Stage", "production"));
        assertEquals("production", environment(url, "production"));
        assertEquals("production", environment("visionary://vis_k@h", "production"));
        assertEquals("", environment(url + "pre%20prod", "production"), "an invalid one counts as missing");
        assertEquals("production", environment("postgres://u@h/db?environment=stage", "production"));

        VisionaryConfig cfg = VisionaryConfig.from(env(Map.of("VISIONARY_DATABASE_URL", url + "stage",
                "VISIONARY_LOG_RETENTION_DAYS", "3", "VISIONARY_SYSTEM_RETENTION_DAYS", "3")));
        assertEquals(0, cfg.logRetentionDays() + cfg.systemRetentionDays(), "the server deletes old rows");
    }

    private static String environment(String url, String variable) {
        return VisionaryConfig.from(env(Map.of("VISIONARY_DATABASE_URL", url, "VISIONARY_ENVIRONMENT", variable)))
                .environment();
    }

    @Test
    void batchesKeepTypesAndNulls() throws Exception {
        Object[] metric = new Object[Table.METRICS.columns.size()];
        metric[0] = "2026-01-01T00:00:00.000Z";
        metric[Table.METRICS.indexOf("value")] = 2.5;
        metric[Table.METRICS.indexOf("count")] = 3L;
        metric[Table.METRICS.indexOf("sum")] = Double.NaN;
        metric[Table.METRICS.indexOf("max")] = Double.POSITIVE_INFINITY;
        Map<Table, List<Object[]>> rows = new LinkedHashMap<>();
        rows.put(Table.RELEASES, List.of(release("a\"é"), release("b\ud83d")));
        rows.put(Table.ERRORS, List.of());
        rows.put(Table.METRICS, List.<Object[]>of(metric));
        PushStore store = store();
        store.createSchema(Table.RELEASES);
        assertEquals(0, store.purgeChunk(Table.RELEASES, "x"));
        store.insert(rows);

        assertEquals(List.of("POST /rows"), paths);
        assertEquals("Bearer vis_k", auth);
        String row = "\"stage\",\"i\",null,\"java\",null,\"Java\"]";
        assertEquals("{\"tables\":[{\"table\":\"releases\",\"columns\":[\"" + String.join("\",\"", Table.RELEASES.columns)
                + "\"],\"rows\":[[\"2026-01-01T00:00:00.000Z\",\"a\\\"é\"," + row
                + ",[\"2026-01-01T00:00:00.000Z\",\"b?\"," + row + "]},{\"table\":\"metrics\",\"columns\":[\""
                + String.join("\",\"", Table.METRICS.columns) + "\"],\"rows\":[[\"2026-01-01T00:00:00.000Z\","
                + "null,null,null,null,null,null,null,null,2.5,3,null,null,null,null]]}]}", bodies.get(0));
        assertEquals(500, store.batchSize());
        assertEquals(4, store.parallelWrites());
    }

    @Test
    void largeBatchesAreSplit() throws Exception {
        String big = "a".repeat(1500 << 10);
        List<Object[]> rows = new ArrayList<>();
        for (int i = 0; i < 5; i++) {
            rows.add(release(big));
        }
        rows.add(release("a".repeat(5 << 20)));
        store().insert(Table.RELEASES, rows);

        List<Integer> counts = new ArrayList<>();
        for (String b : bodies) {
            JsonNode sent = JSON.readTree(b).path("tables").path(0).path("rows");
            assertTrue(b.length() <= PushStore.MAX_JSON || sent.size() == 1, b.length() + " bytes");
            counts.add(sent.size());
        }
        assertEquals(List.of(2, 2, 1, 1), counts);
    }

    @Test
    void readsSettings() throws Exception {
        PushStore store = store();
        assertEquals("[requests.skip, [\"/health\"]]", Arrays.toString(store.select(RequestSkip.SETTINGS_QUERY).get(0)));
        assertEquals("[[\"/health\"]]", Arrays.toString(store.select(RateLimits.VERSION_QUERY).get(0)));
        for (String sql : List.of(RateLimits.CONFIG_QUERY, AppLogs.SETTINGS_QUERY, VisionaryProfiler.SETTINGS_QUERY,
                SystemSampler.SETTING_QUERY)) {
            store.select(sql);
        }
        assertEquals(List.of("GET /settings?prefix=requests.", "GET /settings?name=ratelimit.version",
                "GET /settings?name=ratelimit.config", "GET /settings?prefix=logs.", "GET /settings?prefix=profile.",
                "GET /settings?name=config.sdk_system_metrics"), paths);
        assertThrows(IOException.class, () -> store.select("SELECT 1"));
    }

    @Test
    void retriesOnlyWhatCanSucceed() throws Exception {
        PushStore store = store();
        long deadline = System.nanoTime() + Duration.ofSeconds(60).toNanos();
        for (int status : new int[] {400, 401, 404, 413, 301}) {
            assertNull(store.retryDelay(new PushStore.PushException(status, "", 0), 1, deadline), "" + status);
        }
        for (int status : new int[] {408, 429, 500, 502, 503}) {
            assertEquals(Duration.ofSeconds(1),
                    store.retryDelay(new PushStore.PushException(status, "", 0), 1, deadline), "" + status);
        }
        List<Long> waits = new ArrayList<>();
        for (int attempt = 1; attempt <= 6; attempt++) {
            waits.add(store.retryDelay(new IOException("refused"), attempt, deadline).toSeconds());
        }
        assertEquals(List.of(1L, 2L, 4L, 8L, 10L, 10L), waits);
        assertEquals(5, store.retryDelay(new PushStore.PushException(429, "", 5), 1, deadline).toSeconds());
        assertEquals(30, store.retryDelay(new PushStore.PushException(429, "", 900), 1, deadline).toSeconds());
        assertNull(store.retryDelay(new IOException("refused"), 5, System.nanoTime() + 9_000_000_000L), "out of time");
        assertNull(store.retryDelay(new InterruptedException(), 1, deadline));

        D1Store other = new D1Store("http://h", "a", "d", "t", JSON);
        assertEquals(Duration.ofSeconds(2), other.retryDelay(new IOException("x"), 2, 0));
        assertNull(other.retryDelay(new IOException("x"), 3, Long.MAX_VALUE));
    }

    @Test
    void failuresAreReadable() throws Exception {
        PushStore store = store();
        failRows.addAll(List.of(401, 302));
        PushStore.PushException e = assertThrows(PushStore.PushException.class,
                () -> store.insert(Table.RELEASES, List.<Object[]>of(release("a"))));
        assertEquals("visionary push: status 401: No", e.getMessage());
        assertEquals(7, e.retryAfter);
        e = assertThrows(PushStore.PushException.class,
                () -> store.insert(Table.RELEASES, List.<Object[]>of(release("a"))));
        assertEquals(302, e.status);
        assertEquals(List.of("POST /rows", "POST /rows"), paths, "redirects are not followed");

        answer = "<html>";
        e = assertThrows(PushStore.PushException.class,
                () -> store.insert(Table.RELEASES, List.<Object[]>of(release("a"))));
        assertFalse(e.retryable());

        server.stop(0);
        IOException refused = assertThrows(IOException.class,
                () -> store.insert(Table.RELEASES, List.<Object[]>of(release("a"))));
        assertFalse(refused.toString().contains("vis_k") || refused.toString().contains("://"), refused.toString());
    }

    @Test
    void rejectedRowsWarnOnce() throws Exception {
        Logger logger = (Logger) LoggerFactory.getLogger(PushStore.class);
        ListAppender<ILoggingEvent> seen = new ListAppender<>();
        seen.start();
        logger.addAppender(seen);
        try {
            answer = "{\"written\":0,\"rejected\":1}";
            PushStore store = store();
            store.insert(Table.RELEASES, List.<Object[]>of(release("a")));
            store.insert(Table.RELEASES, List.<Object[]>of(release("a")));
            assertEquals(1, seen.list.size());
        } finally {
            logger.detachAppender(seen);
        }
    }

    /** java.net.URI has no host for these, so HttpClient cannot take them. The proxy stands in for DNS. */
    @Test
    void hostsWithUnderscores() throws Exception {
        ProxySelector before = ProxySelector.getDefault();
        ProxySelector.setDefault(new ProxySelector() {
            @Override
            public List<Proxy> select(URI uri) {
                return List.of(new Proxy(Proxy.Type.HTTP, server.getAddress()));
            }

            @Override
            public void connectFailed(URI uri, SocketAddress sa, IOException ioe) {
            }
        });
        try {
            PushStore store = new PushStore("visionary://vis_k@visionary_web:8090?tls=off", JSON);
            store.insert(Table.RELEASES, List.<Object[]>of(release("a")));
            assertEquals(1, store.select(RequestSkip.SETTINGS_QUERY).size());
            failRows.addAll(List.of(401, 503));
            for (int status : new int[] {401, 503}) {
                PushStore.PushException e = assertThrows(PushStore.PushException.class,
                        () -> store.insert(Table.RELEASES, List.<Object[]>of(release("a"))));
                assertEquals("visionary push: status " + status + ": No", e.getMessage());
                assertEquals(7, e.retryAfter);
            }
        } finally {
            ProxySelector.setDefault(before);
        }
        assertEquals("Bearer vis_k", auth);
        assertEquals(Set.of("visionary_web:8090"), Set.copyOf(hosts));
        assertEquals(1, JSON.readTree(bodies.get(0)).path("tables").size());
    }

    @Test
    void parallelBatchesAllArrive() throws Exception {
        LogWriter w = new LogWriter(store(), ORIGIN, Set.of(), null);
        for (int i = 0; i < 4000; i++) {
            w.enqueue(new LogRecord(Instant.now(), LogRules.INFO, null, "line " + i));
        }
        w.start();
        w.close(Duration.ofSeconds(20));
        assertEquals(4000, w.written());
        Set<String> messages = new HashSet<>();
        for (String b : bodies) {
            for (JsonNode row : JSON.readTree(b).path("tables").path(0).path("rows")) {
                messages.add(row.path(Table.APP_LOGS.indexOf("message")).asText());
            }
        }
        assertEquals(8, bodies.size());
        assertEquals(4000, messages.size());
    }

    @Test
    void agentPushesAndRetriesTheSameBytes() throws Exception {
        retryAfter = "1";
        failRows.add(503);
        Map<String, Object> values = Map.of("VISIONARY_DATABASE_URL", url() + "?environment=stage",
                "VISIONARY_ENVIRONMENT", "production", "VISIONARY_RELEASE", "v1", "VISIONARY_SYSTEM_METRICS", "false",
                "VISIONARY_PACKAGES", "false", "VISIONARY_METRICS", "false");
        StaticListableBeanFactory beans = new StaticListableBeanFactory();
        VisionaryAgent agent = new VisionaryAutoConfiguration().visionaryAgent(env(values),
                beans.getBeanProvider(DataSource.class), beans.getBeanProvider(VisionaryUserLookup.class), beans);
        assertTrue(agent.enabled());
        assertEquals("stage", agent.origin().environment());
        agent.start();
        agent.destroy();
        assertEquals(1, agent.writer().written());
        assertEquals(0, agent.writer().dropped());
        assertEquals(2, bodies.size());
        assertEquals(bodies.get(0), bodies.get(1));
        assertTrue(bodies.get(0).contains("\"stage\""));
    }
}
