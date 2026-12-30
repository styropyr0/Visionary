package io.github.styropyr0.visionary;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URI;
import java.net.URL;
import java.net.URLEncoder;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.net.http.HttpTimeoutException;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.zip.Deflater;
import java.util.zip.GZIPOutputStream;

import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;

import org.apache.commons.logging.Log;
import org.apache.commons.logging.LogFactory;

/**
 * Sends rows to the Visionary server over HTTP instead of a database (SPEC.md
 * "Pushing over HTTP"). The server creates the tables and deletes old rows itself.
 */
final class PushStore implements Store {

    private static final Log log = LogFactory.getLog(PushStore.class);
    /** Splits a batch into requests; the server takes 16 MB. */
    static final int MAX_JSON = 4 << 20;
    private static final Duration REQUEST_TIMEOUT = Duration.ofSeconds(30);
    private static final Duration CONNECT_TIMEOUT = Duration.ofSeconds(10);
    private static final byte[] BODY_START = utf8("{\"tables\":[");
    private static final byte[] TABLE_END = utf8("]}");
    private static final byte[] BODY_END = utf8("]}]}");
    private static final Pattern SETTING_QUERY =
            Pattern.compile("FROM visionary_settings WHERE name (LIKE|=) '([^'%]*)%?'$");

    private final String base;
    private final String authorization;
    private final ObjectMapper json;
    /** Null for a host java.net.URI does not accept, such as a Docker service with an underscore. */
    private final HttpClient http;
    private final AtomicBoolean rejectedLogged = new AtomicBoolean();

    PushStore(String url, ObjectMapper json) {
        PushUrl target = PushUrl.parse(url);
        this.base = target.base;
        this.authorization = "Bearer " + target.key;
        this.json = json;
        URI uri;
        try {
            uri = URI.create(base);
        } catch (IllegalArgumentException e) {
            throw PushUrl.invalid();
        }
        this.http = uri.getHost() == null ? null : HttpClient.newBuilder()
                .connectTimeout(CONNECT_TIMEOUT)
                // A redirect could take the key elsewhere
                .followRedirects(HttpClient.Redirect.NEVER)
                .version(base.startsWith("https:") ? HttpClient.Version.HTTP_2 : HttpClient.Version.HTTP_1_1)
                .build();
    }

    /** An answer other than 200. */
    static final class PushException extends IOException {
        private static final long serialVersionUID = 1L;

        final int status;
        final int retryAfter;

        PushException(int status, String message, int retryAfter) {
            super("visionary push: status " + status + ": " + message);
            this.status = status;
            this.retryAfter = retryAfter;
        }

        boolean retryable() {
            return status == 429 || status == 408 || status >= 500;
        }
    }

    @Override
    public void createSchema(Table table) {
        // the server's job
    }

    @Override
    public long purgeChunk(Table table, String cutoff) {
        return 0; // the server's job
    }

    @Override
    public int batchSize() {
        return JdbcStore.BATCH_SIZE;
    }

    @Override
    public int parallelWrites() {
        return JdbcStore.PARALLEL_WRITES;
    }

    /** 1, 2, 4, 8, then 10 s, or Retry-After when longer, until the deadline. */
    @Override
    public Duration retryDelay(Exception e, int attempt, long deadline) {
        if (!(e instanceof IOException) || e instanceof PushException p && !p.retryable()) {
            return null;
        }
        long seconds = Math.min(1L << Math.min(attempt - 1, 4), 10);
        if (e instanceof PushException p) {
            seconds = Math.max(seconds, Math.min(p.retryAfter, 30));
        }
        Duration wait = Duration.ofSeconds(seconds);
        return deadline - System.nanoTime() > wait.toNanos() ? wait : null;
    }

    @Override
    public void insert(Map<Table, List<Object[]>> rows) throws IOException, InterruptedException {
        insert(rows, System.nanoTime() + WriterFlushes.RETRY_FOR.toNanos());
    }

    /** A retry sends the same bytes again, which the server recognises and does not store twice. */
    @Override
    public void insert(Map<Table, List<Object[]>> rows, long deadline) throws IOException, InterruptedException {
        ByteArrayOutputStream body = new ByteArrayOutputStream();
        for (Map.Entry<Table, List<Object[]>> e : rows.entrySet()) {
            byte[] head = utf8("{\"table\":\"" + e.getKey().name + "\",\"columns\":[\""
                    + String.join("\",\"", e.getKey().columns) + "\"],\"rows\":[");
            boolean open = false;
            for (Object[] values : e.getValue()) {
                byte[] row = encode(values);
                if (body.size() > 0
                        && body.size() + TABLE_END.length + 1 + head.length + row.length + BODY_END.length > MAX_JSON) {
                    send(body, deadline);
                    open = false;
                }
                if (open) {
                    body.write(',');
                } else {
                    if (body.size() == 0) {
                        body.writeBytes(BODY_START);
                    } else {
                        body.writeBytes(TABLE_END);
                        body.write(',');
                    }
                    body.writeBytes(head);
                    open = true;
                }
                body.writeBytes(row);
            }
        }
        if (body.size() > 0) {
            send(body, deadline);
        }
    }

    private void send(ByteArrayOutputStream body, long deadline) throws IOException, InterruptedException {
        body.writeBytes(BODY_END);
        long left = deadline - System.nanoTime();
        if (left <= 0) {
            throw new HttpTimeoutException("visionary push: out of time");
        }
        Duration timeout = left < REQUEST_TIMEOUT.toNanos() ? Duration.ofNanos(left) : REQUEST_TIMEOUT;
        long rejected = call("POST", "/rows", body.toByteArray(), timeout).path("rejected").asLong(0);
        body.reset();
        if (rejected > 0 && rejectedLogged.compareAndSet(false, true)) {
            log.warn("visionary: the server did not take every row (" + rejected
                    + " rejected); it may be older than this SDK");
        }
    }

    /** Through a string: Jackson refuses to write half a surrogate pair as bytes, and capped text can end in one. */
    private byte[] encode(Object[] row) {
        Object[] out = row.clone();
        for (int i = 0; i < out.length; i++) {
            if (out[i] instanceof Double d && !Double.isFinite(d)) {
                out[i] = null;
            }
        }
        try {
            return utf8(json.writeValueAsString(out));
        } catch (JsonProcessingException e) {
            throw new IllegalStateException("visionary push: cannot encode a row", e);
        }
    }

    /** Answers the settings reads, the only ones the SDK makes. */
    @Override
    public List<String[]> select(String sql) throws IOException, InterruptedException {
        Matcher m = SETTING_QUERY.matcher(sql);
        if (!m.find()) {
            throw new IOException("visionary push: this read is not available");
        }
        boolean prefix = m.group(1).equals("LIKE");
        JsonNode answer = call("GET", "/settings?" + (prefix ? "prefix=" : "name=")
                + URLEncoder.encode(m.group(2), StandardCharsets.UTF_8), null, REQUEST_TIMEOUT);
        List<String[]> out = new ArrayList<>();
        for (JsonNode s : answer.path("settings")) {
            String value = s.path(1).asText();
            out.add(prefix ? new String[] {s.path(0).asText(), value} : new String[] {value});
        }
        return out;
    }

    @Override
    public String describe() {
        return "the Visionary server over HTTP";
    }

    @Override
    public void close() {
        // HttpClient has nothing to release on Java 17.
    }

    private record Reply(int status, byte[] body, String retryAfter) {
    }

    private JsonNode call(String method, String path, byte[] body, Duration timeout)
            throws IOException, InterruptedException {
        byte[] payload = body == null ? null : gzip(body);
        Reply reply = http == null
                ? viaConnection(method, path, payload, timeout)
                : viaClient(method, path, payload, timeout);
        JsonNode node;
        try {
            node = json.readTree(reply.body);
        } catch (IOException e) {
            node = null;
        }
        if (reply.status != 200) {
            throw failure(reply, node);
        }
        if (node == null || !node.isObject()) {
            throw new PushException(404, "the answer is not from a Visionary server with data push; "
                    + "check the host in the URL and the server's version", 0);
        }
        return node;
    }

    private static PushException failure(Reply reply, JsonNode node) {
        String message = node == null ? "" : node.path("error").asText("");
        if (reply.status >= 300 && reply.status < 400) {
            message = "the server redirects; use the address it redirects to in the visionary:// URL";
        } else if (message.isEmpty()) {
            message = "no reason given";
        }
        int retryAfter = 0;
        try {
            retryAfter = reply.retryAfter == null ? 0 : Integer.parseInt(reply.retryAfter.trim());
        } catch (NumberFormatException e) {
            // a date: the usual wait will do
        }
        return new PushException(reply.status, message, retryAfter);
    }

    private Reply viaClient(String method, String path, byte[] payload, Duration timeout)
            throws IOException, InterruptedException {
        HttpRequest.Builder req = HttpRequest.newBuilder(URI.create(base + path)).header("Authorization", authorization);
        if (payload == null) {
            req.method(method, HttpRequest.BodyPublishers.noBody());
        } else {
            req.method(method, HttpRequest.BodyPublishers.ofByteArray(payload))
                    .header("Content-Type", "application/json")
                    .header("Content-Encoding", "gzip");
        }
        // HttpRequest.timeout stops counting at the headers, so the wait here is what limits the body
        CompletableFuture<HttpResponse<byte[]>> sent = http.sendAsync(req.build(), HttpResponse.BodyHandlers.ofByteArray());
        try {
            HttpResponse<byte[]> resp = sent.get(timeout.toMillis(), TimeUnit.MILLISECONDS);
            return new Reply(resp.statusCode(), resp.body(), resp.headers().firstValue("Retry-After").orElse(null));
        } catch (TimeoutException e) {
            sent.cancel(true);
            throw new HttpTimeoutException("visionary push: no answer in time");
        } catch (InterruptedException e) {
            sent.cancel(true);
            throw e;
        } catch (ExecutionException e) {
            throw new IOException("visionary push: " + e.getCause(), e.getCause());
        }
    }

    private Reply viaConnection(String method, String path, byte[] payload, Duration timeout) throws IOException {
        HttpURLConnection conn = (HttpURLConnection) new URL(base + path).openConnection();
        conn.setInstanceFollowRedirects(false);
        conn.setUseCaches(false);
        int millis = (int) Math.max(1, timeout.toMillis());
        conn.setConnectTimeout((int) Math.min(millis, CONNECT_TIMEOUT.toMillis()));
        conn.setReadTimeout(millis);
        conn.setRequestMethod(method);
        conn.setRequestProperty("Authorization", authorization);
        try {
            if (payload != null) {
                conn.setDoOutput(true);
                conn.setRequestProperty("Content-Type", "application/json");
                conn.setRequestProperty("Content-Encoding", "gzip");
                try (OutputStream out = conn.getOutputStream()) {
                    out.write(payload);
                }
            }
            int status = conn.getResponseCode();
            try (InputStream in = status >= 400 ? conn.getErrorStream() : conn.getInputStream()) {
                return new Reply(status, in == null ? new byte[0] : in.readAllBytes(), conn.getHeaderField("Retry-After"));
            }
        } catch (IOException e) {
            conn.disconnect();
            // Its messages can hold the address
            throw new IOException("visionary push: " + e.getClass().getSimpleName());
        }
    }

    private static byte[] gzip(byte[] raw) throws IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream(raw.length / 4 + 64);
        try (GZIPOutputStream zip = new GZIPOutputStream(out) {
            {
                def.setLevel(Deflater.BEST_SPEED);
            }
        }) {
            zip.write(raw);
        }
        return out.toByteArray();
    }

    private static byte[] utf8(String s) {
        return s.getBytes(StandardCharsets.UTF_8);
    }
}
