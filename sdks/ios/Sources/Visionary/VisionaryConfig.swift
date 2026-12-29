import Foundation

/// Settings for `Visionary.start(config:)`.
public struct VisionaryConfig {
    /// The Visionary server, e.g. `https://visionary.example.com`. Events go to
    /// `<endpoint>/api/ingest/client` unless the URL already ends with that path.
    public var endpoint: URL
    /// A public client key (Settings → API keys, scope Client ingest).
    public var key: String
    /// Where this build runs, e.g. `production` or `stage`. Required: it is trimmed and lowercased,
    /// and must start with a letter or digit and hold up to 63 letters, digits, `.`, `_` or `-`.
    /// Without a valid one the SDK prints one warning and sends nothing.
    public var environment: String
    /// The user-facing version; defaults to `CFBundleShortVersionString`.
    public var appVersion: String?
    /// The build or commit releases are grouped by; defaults to `CFBundleVersion`.
    public var version: String?
    /// Fraction of app launches (sessions) that report events, 0 to 1. Errors and crashes are always reported.
    public var sampleRate: Double

    /// How often queued events are sent while the app runs.
    public var flushInterval: TimeInterval = 10
    /// Events kept in memory and on disk while offline; the oldest are dropped beyond this.
    public var maxQueueSize = 500
    /// Record uncaught Objective-C exceptions and fatal signals, sent on the next launch.
    public var captureCrashes = true
    /// Time every view controller of the app automatically by swizzling `viewDidLoad` and
    /// `viewDidAppear(_:)`. Off by default; see `Visionary.screenDidLoad(_:)` for the manual API.
    public var swizzleScreens = false
    /// Where pending events and crash reports are kept; defaults to Application Support/Visionary.
    public var storageDirectory: URL?
    /// Print what the SDK does to the console.
    public var debug = false

    public init(endpoint: URL, key: String, environment: String, appVersion: String? = nil, version: String? = nil, sampleRate: Double = 1) {
        self.endpoint = endpoint
        self.key = key
        self.environment = environment
        self.appVersion = appVersion
        self.version = version
        self.sampleRate = sampleRate
    }

    /// Trimmed and lowercased, or nil when it is not a valid name. Nothing is repaired.
    static func normalizeEnvironment(_ value: String) -> String? {
        let v = value.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return v.range(of: "^[a-z0-9][a-z0-9._-]{0,62}$", options: .regularExpression) == nil ? nil : v
    }
}
