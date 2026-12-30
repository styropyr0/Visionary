package io.github.styropyr0.visionary;

import java.net.IDN;
import java.net.InetAddress;
import java.net.URLDecoder;
import java.net.UnknownHostException;
import java.nio.charset.StandardCharsets;
import java.util.Locale;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * A {@code visionary://KEY@HOST[:PORT][/base/path][?environment=NAME][&tls=on|off]} URL.
 * Taken apart by hand: {@link java.net.URI} finds no host in names with underscores, and its
 * errors repeat the URL, key included.
 */
final class PushUrl {

    private static final String SCHEME = "visionary:";
    private static final Pattern FORM = Pattern.compile(
            "(?i:visionary)://([^/?#]*)@(\\[[0-9A-Fa-f:.]+]|[^/?#@:\\[\\]\\s]+)(?::(\\d{0,5}))?(/[^?#\\s]*)?(?:\\?([^#]*))?(?:#.*)?");
    private static final Pattern KEY = Pattern.compile("[\\x21-\\x7e]+");
    private static final Pattern LOOPBACK_V4 = Pattern.compile("127(\\.\\d{1,3}){3}");

    /** {@code http[s]://HOST[:PORT][/base/path]/api/ingest/push} */
    final String base;
    final String key;
    /** As written in the URL; null when it names none. */
    final String environment;

    private PushUrl(String base, String key, String environment) {
        this.base = base;
        this.key = key;
        this.environment = environment;
    }

    static boolean matches(String url) {
        return url.trim().toLowerCase(Locale.ROOT).startsWith(SCHEME);
    }

    /** Throws an error that names neither the key nor the URL. */
    static PushUrl parse(String raw) {
        Matcher m = FORM.matcher(raw.trim());
        if (!m.matches()) {
            throw invalid();
        }
        String key;
        String host;
        boolean loopback;
        try {
            key = URLDecoder.decode(m.group(1).split(":", 2)[0].replace("+", "%2B"), StandardCharsets.UTF_8);
            host = m.group(2);
            if (host.startsWith("[")) {
                loopback = InetAddress.getByName(host).isLoopbackAddress();
            } else {
                host = IDN.toASCII(host).toLowerCase(Locale.ROOT);
                loopback = host.equals("localhost") || host.endsWith(".localhost")
                        || LOOPBACK_V4.matcher(host).matches();
            }
        } catch (IllegalArgumentException | UnknownHostException e) {
            throw invalid();
        }
        String port = m.group(3) == null || m.group(3).isEmpty() ? "" : ":" + m.group(3);
        if (!KEY.matcher(key).matches() || host.isEmpty()
                || !port.isEmpty() && Integer.parseInt(port.substring(1)) > 65535) {
            throw invalid();
        }
        var query = RateLimits.parseQuery(m.group(5));
        boolean tls = switch (query.getOrDefault("tls", "").toLowerCase(Locale.ROOT)) {
            case "" -> !loopback;
            case "off", "false", "0" -> false;
            case "on", "true", "1" -> true;
            default -> throw new IllegalArgumentException("tls in the visionary:// URL must be on or off");
        };
        String path = m.group(4) == null ? "" : m.group(4).replaceAll("/+$", "");
        String environment = query.getOrDefault("environment", "");
        return new PushUrl((tls ? "https://" : "http://") + host + port + path + "/api/ingest/push", key,
                environment.isEmpty() ? null : environment);
    }

    static IllegalArgumentException invalid() {
        return new IllegalArgumentException("the visionary:// URL is not valid; copy it again from "
                + "Settings → API keys (visionary://KEY@host?environment=production)");
    }
}
