import { Shapes, type LucideIcon } from "lucide-react";
import type { Route } from "../components/Sidebar";

/**
 * The How to use page: a section per page, in sidebar order, with the steps to
 * get something done there. What each page shows comes from HELP; this adds
 * the doing. Text marks code and labels with **backticks**. A shot names a file
 * in assets/guide/ without its extension.
 */

export interface GuideStep {
  title: string;
  text: string;
  shot?: string;
  caption?: string;
}

export interface GuideSection {
  id: string;
  group: string;
  title: string;
  /** The page it describes; its HELP text fills "What it shows" and "Good to know". */
  route?: Route;
  icon?: LucideIcon;
  intro: string;
  shot?: string;
  caption?: string;
  steps: GuideStep[];
}

export const GUIDE: GuideSection[] = [
  {
    id: "start",
    group: "Start here",
    title: "Getting started",
    intro:
      "Visionary reads one database that your services write to. Add an SDK to each service, give it the same database as this server, and every page fills in within seconds. Nothing on this page needs a restart.",
    shot: "start",
    caption: "The API overview of a shop with two services, a few minutes after they were connected.",
    steps: [
      {
        title: "Connect a service",
        text: "Open **Help** in the top right of any page and follow **1. Add the SDK to your service**: install the package, add its middleware, and set `VISIONARY_DATABASE_URL`, `VISIONARY_SERVICE` and `VISIONARY_ENVIRONMENT`. If the service runs somewhere that shouldn't reach the database, create a **Data push** key in **Settings → API keys** and use the `visionary://` URL it gives you as `VISIONARY_DATABASE_URL`: the service then sends to this server over HTTP. Browser and mobile apps post to this server instead, with a client key from **Settings → API keys**.",
      },
      {
        title: "Pick a time range",
        text: "Every page follows the range in the top bar: **Last 15 minutes** up to **Last 30 days**, or **Custom range** with a start and end. Tiles compare with the period before, of the same length.",
      },
      {
        title: "Refresh, or let it refresh",
        text: "The round arrow reloads the page. The menu next to it refreshes on its own every 30 seconds to 15 minutes; it needs a relative range such as **Last 1 hour**.",
      },
      {
        title: "Ask for help where you are",
        text: "**Help** on each page says what it shows, how to read it and what it needs from your code, with snippets in your language. Panels have **Show table** to see the numbers and **Inspect query** to see the SQL behind them.",
      },
      {
        title: "Make it yours",
        text: "**Settings → Preferences** sets your start page, the range and refresh a visit starts with, the theme, time zone and clock. The moon or sun at the bottom of the sidebar switches the theme, and **Collapse** folds the sidebar to icons.",
      },
    ],
  },
  {
    id: "concepts",
    group: "Start here",
    title: "How the data fits together",
    icon: Shapes,
    intro:
      "A few words that every page uses: services, requests and their calls, traces and logs, and where each comes from. Knowing which source fills which page tells you what to add when a page stays empty.",
    steps: [
      {
        title: "Services",
        text: "A service is one app that sends data: `shop-api`, a worker, a second backend. It is only a name stamped on everything that app writes, so there is nothing to register: a service appears as soon as data arrives with its name. Server SDKs take it from `VISIONARY_SERVICE`, OpenTelemetry from `OTEL_SERVICE_NAME`, browser and mobile SDKs from the app name you give them. Without one, rows have no service and several apps can't be told apart. Service filters, the service map and **Workspaces** all go by this name.",
      },
      {
        title: "Instances and versions",
        text: "An **instance** is one running copy of a service: a pod, a container, a machine (the hostname unless you set one). Three replicas are one service with three instances. A **version** is the release that is deployed, from `VISIONARY_RELEASE` or the platform's commit variable; it draws the deploy markers and the before-and-after-deploy comparisons.",
      },
      {
        title: "Requests and their calls",
        text: "A **request** is one call your service answered, written by the SDK's middleware (or an OpenTelemetry server span). Each database query, outbound HTTP call, cache or queue call made while answering it is a **span** of that request. **Requests**, **API overview**, **Performance**, **Queries** and **Dependencies** are all built from these rows, so they need the SDK (or OpenTelemetry instrumentation) inside the app.",
      },
      {
        title: "Traces",
        text: "A **trace** is the same requests and calls, followed across services. Each row also carries a trace ID; a service that calls another passes it on in the `traceparent` header, and the service it reaches records its work under the same ID. With one service, a trace is that request's waterfall. With several, **Traces** joins every service's piece of one user action into one timeline and draws the service map. It is not a separate collector: the same SDK rows, with three IDs added.",
      },
      {
        title: "Logs, and what they don't do",
        text: "**Logs** holds lines from the SDKs, the host agent, log shippers, syslog, OpenTelemetry and plain HTTP. SDK lines are linked to the request that wrote them; others are linked when they carry a `trace_id` or `request_id`. A log line never becomes a request or a query: an nginx access line is searchable in **Logs** with its method, path and status as fields, but it doesn't show in **Requests**, **Performance** or **Queries**. Use the SDK for linked, request-level detail and the agent or a shipper as the catch-all for everything else the machine writes, crashes included.",
      },
      {
        title: "Production and staging",
        text: "Everything that sends data says which environment it runs in: server SDKs and the host agent from `VISIONARY_ENVIRONMENT` (required: without it they collect nothing) or from their data push URL, browser and mobile SDKs from the `environment` you give them, OpenTelemetry from `deployment.environment.name`. The same service can then run in `production` and `stage` without mixing. The **Environment** switcher in the sidebar picks which one every page shows, and **All environments** shows them together. Alert rules can be limited to one, so stage doesn't page anyone. Data from a source that can't name its environment takes the one set on its API key, or the default in **Settings → Server**. For a hard wall between environments (separate logins, no shared load), run a second Visionary with its own database; **Settings → Configuration** copies rules, dashboards and checks across.",
      },
    ],
  },
  {
    id: "overview",
    group: "API",
    title: "API overview",
    route: "overview",
    intro: "The first page to look at: whether traffic, errors and latency are normal, and which routes and users are behind them.",
    shot: "overview",
    steps: [
      {
        title: "Read the tiles first",
        text: "**Requests**, **Server errors**, **Client errors**, **Median latency**, **p95 latency** and **Active users**, each against the previous period. A red arrow is a change for the worse.",
      },
      {
        title: "Find when it changed",
        text: "**Requests by status**, **Latency percentiles** and **Error rate** show the range over time. Deploy marks on the charts line a step up with the release that caused it.",
      },
      {
        title: "Find where",
        text: "**Routes**, **Top errors** and **Most active users** rank what was busiest and what failed. Then open the route in **Performance** or its requests in **Requests**.",
      },
    ],
  },
  {
    id: "performance",
    group: "API",
    title: "Performance",
    route: "performance",
    intro: "Why the API is slow and for whom: satisfaction scores, the routes that cost the most time, and every call a slow request made.",
    shot: "performance",
    steps: [
      {
        title: "Check the score",
        text: "**Apdex**, **Within N ms** and **Error budget left** say how many requests met your target. The target is set in **Settings → Thresholds**, for all routes or per route.",
      },
      {
        title: "Rank the routes",
        text: "**Routes by server time** puts the routes where speeding up pays most at the top; open one for its latency over time, a request of it call by call, its status codes and slowest requests. **Regressions** lists routes slower than in the previous period.",
      },
      {
        title: "Open a slow request",
        text: "Click a row in **Slowest requests** for its breakdown: each database query and outbound call on a timeline, and **Untracked** for time no call covers. Switch to **By route** to group them, and **Exclude** routes that are slow on purpose.",
        shot: "performance-request",
        caption: "A slow request: its call to api.openai.com takes all of its 1.5 seconds.",
      },
      {
        title: "See where a route's time goes",
        text: "Under **Database and outbound calls**, pick a route in **Endpoint breakdown** to split its time into database, outbound HTTP and its own code. **N+1 suspects** lists calls repeated 10 or more times in one request.",
      },
      {
        title: "Compare two versions",
        text: "Under **Releases**, choose a **Baseline version** and a **Compared version** to see each route side by side. It needs requests from both versions in the range.",
      },
    ],
  },
  {
    id: "logs",
    group: "API",
    title: "Requests",
    route: "logs",
    intro:
      "Every request your services served, searchable, with its headers, bodies and calls. Rows come from the SDK's middleware or OpenTelemetry server spans; log lines, including nginx access lines, stay in Logs.",
    shot: "logs",
    steps: [
      {
        title: "Filter",
        text: "Narrow by status class, method, route, user (ID or @handle) or IP, or search for a path or an exact request ID. Links from other pages arrive with the filters already set.",
      },
      {
        title: "Open a request",
        text: "Click a row for its status, duration, user and service, the errors it raised, its database and outbound calls, and the **Response body**, **Request body** and **Request headers**, with secrets redacted.",
        shot: "logs-detail",
        caption: "One request: every query and outbound call it made, and its body.",
      },
      {
        title: "Go further back",
        text: "**Load older requests** at the bottom continues the list.",
      },
      {
        title: "Leave out noisy paths",
        text: "**Settings → Data → Paths not logged** lists paths no service logs, such as `/healthz` or `/static/*` (a `*` at the end covers everything under it). They still count in throughput and error rates, and their errors and log lines are kept. Services follow a change within 30 seconds.",
      },
    ],
  },
  {
    id: "traces",
    group: "API",
    title: "Traces",
    route: "traces",
    intro: "One request followed through every service it called, and the map of which services call which.",
    shot: "traces",
    caption: "Traces of the last 24 hours, with the services each one touched.",
    steps: [
      {
        title: "Traces and requests",
        text: "A trace is built from the same rows as **Requests**: the requests and calls the SDK already writes, each carrying a trace ID. A request shows one service's part; a trace joins the parts of every service the user's action reached. With a single service, a trace and its request's waterfall show the same thing.",
      },
      {
        title: "Find a trace",
        text: "**Search** lists the traces that started in the range. Narrow them by **Services** (a comma list finds traces that touched all of them), **Route**, a call's name or target such as `SELECT users` or `api.stripe.com`, **Min ms**, or **Only with errors**. Click a row to open it.",
      },
      {
        title: "Read a trace",
        text: "The timeline puts every request and call of every service on one time axis, each under the span it was made in. Colours mean the kind, the same on every page: slate for a request, blue for a database query, orange for an outbound HTTP call, green for a cache, amber for a queue, dark green for background work; each request row names its service. Failed rows are outlined. Click a row for its service, target and statement; on a request, **Open the request** shows its full breakdown, body and headers. Errors and log lines that carry the trace are listed with it.",
        shot: "trace",
        caption: "One checkout through four services, with the log lines it wrote.",
      },
      {
        title: "Get there from anywhere",
        text: "A request in **Requests** or **Performance** has **Open trace** above its calls, and a log line in **Logs** has **Open its trace**. A trace's address is `#/traces/<trace id>`, so you can paste one from a log or another tool.",
      },
      {
        title: "Use the service map",
        text: "**Service map** draws each service and the databases, hosts, caches and queues it calls. Arrows are thicker for more calls and turn amber or red with failures; hover one for its rate, failures and p95, or **Show table** for all of them. Drag the canvas to pan, scroll or pinch to zoom, drag a box to move it (the map remembers where you put it in this browser); the buttons in the corner zoom, fit the map and put moved boxes back. **Focus** keeps one service and what is one or two hops from it; the other filters hide quiet arrows, show only failing ones or one kind of call. **Compare with the window before** marks what changed: rate changes, new arrows, and calls that stopped. Click a box for its trend, callers and calls, slowest routes, errors, deploys and instances, with links to its traces and logs. Click an arrow for its trend and the routes it calls, and to set an alert when those calls fail, slow down or stop.",
        shot: "traces-map",
        caption: "Services, the databases and hosts they call, and the calls between them.",
      },
      {
        title: "Connect more services",
        text: "Calls between services join up when the caller sends `traceparent` and the service it calls records it. See **Help** on this page, **Follow requests across services**.",
      },
    ],
  },
  {
    id: "locations",
    group: "API",
    title: "Locations",
    route: "locations",
    intro: "Where your requests come from, and which places get a slow or failing API.",
    steps: [
      {
        title: "Wait for the location database",
        text: "Visionary downloads **GeoLite2 City** from GitHub by itself and refreshes it daily, so there is nothing to set up. To use your own file, such as **DB-IP City Lite**, enter its path on the server or a download link in **Settings → Server → Threat intelligence → Location database**. Clear the setting to do without; Security and Access use it too. A server that can't reach github.com needs a path.",
      },
      {
        title: "Look around",
        text: "Drag the **Globe** to turn it, scroll to zoom, or switch to **Map** to see every country at once. Hover for the numbers. The arrow keys, `+` and `-` work once it has focus.",
      },
      {
        title: "Change what the colours mean",
        text: "**Volume**, **Avg latency**, **p95 latency** and **Server errors** recolour the countries along the gradient below. The dots are cities, sized by their requests.",
      },
      {
        title: "Open a country",
        text: "Click it on the globe or in **Countries** for its traffic and latency over time, cities, routes, status codes, networks and busiest addresses. An address opens its requests in **Requests**.",
      },
      {
        title: "See where one request came from",
        text: "**Requests** has a **Location** column, and an open request or trace shows the city, country and network next to the address.",
      },
      {
        title: "When locations are unknown",
        text: "**Unknown location** says why. Private addresses usually mean the service sees its proxy or load balancer instead of the user: have that send `X-Forwarded-For`.",
      },
    ],
  },
  {
    id: "errors",
    group: "API",
    title: "Errors",
    route: "errors",
    intro: "Exceptions and panics grouped into issues, with the stack, the versions they appear in and the requests that raised them.",
    shot: "errors",
    steps: [
      {
        title: "Triage the list",
        text: "Filter **Status** to **New** or **Regressed** to see what this range brought. Search by type, message or route.",
      },
      {
        title: "Open an issue",
        text: "Click an issue for its occurrences over time, the versions and instances it appears on, its stack trace, and the routes and users it reached. **View request** on a recent occurrence opens the request that failed.",
        shot: "errors-issue",
        caption: "One issue: when it happens, where it comes from and who it reached.",
      },
      {
        title: "Ask why",
        text: "**Ask the analyst** opens Explore with a question about this issue already written.",
      },
    ],
  },
  {
    id: "queries",
    group: "API",
    title: "Queries",
    route: "queries",
    intro:
      "Every SQL statement your services run, the routes that run them, and what a deploy changed. Statements come from the SDK's database hook (or OpenTelemetry database spans); a database's own slow-query log goes to Logs, not here.",
    shot: "queries",
    steps: [
      {
        title: "Find the statement to tune",
        text: "**Catalogue** lists each distinct statement with its calls, latency and total time. Sort by total time; **Load more statements** at the bottom of the list brings the next hundred. Click a statement for its calls over time, distribution, the routes that run it and its slowest calls.",
        shot: "queries-detail",
        caption: "One statement: its latency, the routes that run it and its slowest calls.",
      },
      {
        title: "Spot N+1 loops",
        text: "**Per route** shows how many queries a request makes. A route whose queries per request run far above its median is usually querying once per item.",
      },
      {
        title: "Check a deploy",
        text: "**After a deploy** compares each statement before and after a release. Pick the **Deploy** and the **Window** either side.",
      },
      {
        title: "Ask for a plan",
        text: "Open a statement and look at its **Query plan**: your SDK runs EXPLAIN, Visionary points out full scans and suggests the index to add, and **Explain in plain words** asks the analyst. This needs the explainer hook; see **Help** on this page. Anywhere else a statement appears (a request's calls, a route), **Open in Query Viewer** brings you here with it open.",
      },
    ],
  },
  {
    id: "dependencies",
    group: "API",
    title: "Dependencies",
    route: "dependencies",
    intro: "The third-party APIs your services call, watched like routes of your own.",
    shot: "dependencies",
    steps: [
      {
        title: "Compare the hosts",
        text: "The tiles give total calls, failures and the slowest host. **p95 by host** shows which one slowed down and when.",
      },
      {
        title: "Open a host",
        text: "Click a host in the table for its URLs, the routes that call it and its slowest calls. Click a slow call to open the request it was part of.",
      },
    ],
  },
  {
    id: "profiles",
    group: "API",
    title: "CPU profiles",
    route: "profiles",
    intro: "Flame graphs of where your services spend CPU while they serve requests.",
    shot: "profiles",
    steps: [
      {
        title: "Turn profiling on",
        text: "An admin turns it on in **Settings → Profiling**, for every service or chosen ones, and sets how often a profile is taken. **Profile now** asks for one straight away; it shows up in about a minute.",
      },
      {
        title: "Read the graph",
        text: "Each frame is as wide as the CPU spent in it and what it called. Click a frame to zoom in. The table under the graph lists the functions that did the most work themselves.",
      },
      {
        title: "Narrow it down",
        text: "Pick a route in **Profiles** to merge only the profiles taken while it was busy, or click a profile in the table to see just that one. **Service** appears when several services are profiled.",
      },
    ],
  },
  {
    id: "frontend",
    group: "Apps",
    title: "Frontend",
    route: "frontend",
    intro: "What your users experience in the browser and in your mobile apps.",
    shot: "frontend",
    steps: [
      {
        title: "Connect an app",
        text: "Create a client key in **Settings → API keys**, then add the browser, Android or iOS SDK; **Help** on this page has the snippet. For a website, also add its origin under **Settings → Server → Ingest**.",
      },
      {
        title: "Check Web Vitals",
        text: "LCP, INP, CLS, FCP and TTFB are rated good, needs improvement or poor at the 75th percentile, per page. **App** in the top bar narrows to Web, Android or iOS.",
      },
      {
        title: "Compare devices and versions",
        text: "**Breakdown** splits the numbers by app, app version, device, OS or country, so a slow screen on low-end phones stands out.",
      },
      {
        title: "Open a client error",
        text: "Click a row in **Error groups** for its message, stack trace, device, page and its latest occurrences.",
      },
      {
        title: "Turn on session replay",
        text: "Switch on **Accept session replays** in **Settings → Server → Ingest**, then pass `replay: { sampleRate: 0.05, onErrorSampleRate: 1 }` to the browser SDK's `init`: 5% of sessions are recorded whole, and the others send their last minute only when an error happens. Inputs are masked in the browser; passwords, emails, phone numbers and card fields are never recorded. Add `data-visionary-mask` to an element to mask its text, or `data-visionary-block` to leave it out. Replays are kept 7 days (**Settings → Data**) and **Session replay storage** caps their size; the oldest go first.",
      },
      {
        title: "Watch a session",
        text: "In **Recent sessions**, a play icon marks sessions with a replay. Open one and choose **Replay**: play, pause, change the speed, or click the bar. The marks on it are page loads, API calls, errors and server logs; click one to jump just before it. **Skip inactivity** jumps over idle stretches.",
        shot: "frontend-replay",
        caption: "A session's replay, with its page loads, API calls and errors on the scrubber.",
      },
    ],
  },
  {
    id: "system",
    group: "System",
    title: "System",
    route: "system",
    intro: "The machines and processes behind your services: CPU, memory, disk, network, the runtime and the database pool.",
    shot: "system",
    steps: [
      {
        title: "Pick an instance",
        text: "**Instance** in the top bar narrows the page to one server. Each SDK reports the process it runs in; the host agent adds the whole machine.",
      },
      {
        title: "Look for saturation",
        text: "The tiles show the latest reading. Charts follow under **CPU**, **Memory**, **Pressure**, **Virtual memory**, **Disk**, **Network**, **System limits**, **Thermals**, **Process and runtime** and **Database pool**; waiting for a database connection above zero means the pool is too small.",
      },
      {
        title: "Read pressure and memory",
        text: "**Pressure** is the share of time tasks stalled waiting for CPU, memory or disk (Linux). Worry when memory or I/O pressure stays above a few percent, or full pressure is above zero. Under **Virtual memory**, major page faults and swap in read memory back from disk: a steady stream of either means the machine needs more memory. Reclaim scanning far above pages reclaimed means the kernel is struggling to free any.",
      },
      {
        title: "Check limits and heat",
        text: "**System limits** shows the kernel tables that fail quietly: open file handles against fs.file-max, tracked connections against nf_conntrack_max (a full table drops new connections), sockets in TIME_WAIT and CLOSE_WAIT, and UDP datagrams dropped for full buffers. **Thermals** shows the hottest CPU sensor, the clock against its maximum and throttle events; a hot CPU slows itself down. Alerts has presets for each of these.",
      },
      {
        title: "Watch GPUs",
        text: "With NVIDIA (nvidia-smi, Linux and Windows) or AMD (amdgpu, Linux) GPUs, a **GPUs** section appears. With the host agent each GPU gets a card with its use, memory, temperature and power over time, and a table lists the processes holding GPU memory. `VISIONARY_AGENT_GPU=off` or `VISIONARY_SYSTEM_GPU=false` turns it off.",
      },
      {
        title: "See what fills a disk",
        text: "With the host agent, **Storage** shows each disk's biggest directories as a bar, with what is inside the largest of them, and what Docker's images, containers, volumes and build cache take. The agent scans every 6 hours on one thread at the lowest CPU and disk priority, so it does not slow the machine; `VISIONARY_AGENT_STORAGE_SCAN=12h` changes how often, `off` stops it. A container's own writable layer shows on its page in Containers.",
      },
      {
        title: "Investigate a spike",
        text: "**Notable moments** lists the busiest intervals. **Investigate** opens Explore with the question asked for you.",
      },
      {
        title: "Add the host agent",
        text: "For drives, top processes, failed systemd services and containers, install the agent on the machine. The steps are under **Add the host agent** on this page.",
      },
    ],
  },
  {
    id: "containers",
    group: "System",
    title: "Containers",
    route: "containers",
    intro: "Docker and Podman containers on the machines the host agent watches, and services on container platforms that report their own limits.",
    shot: "containers",
    caption: "Before any container reports, the page shows how to connect one.",
    steps: [
      {
        title: "Connect containers",
        text: "Install the host agent on the machine running Docker or Podman. A service on Railway, Render, Kubernetes, Cloud Run, ECS or Azure Container Apps shows here on its own through its SDK.",
      },
      {
        title: "Find the unhealthy ones",
        text: "**Running**, **Unhealthy**, **Restarts** and **Out-of-memory kills** sum up the range. Search the table and click a container for its CPU and memory against its limits, its I/O and its events. **By project** groups them by Compose project with each one's totals. **To check** flags settings that can control the machine, vulnerable or outdated images, and memory on its way to the limit.",
      },
      {
        title: "Find out why one went down",
        text: "Restarts, out-of-memory kills, exits and redeploys are marked on the container's CPU and memory charts. Click a row under **Events** for the exit code, the failing health check's output and the last 20 log lines before it. The log lines need `VISIONARY_AGENT_LOGS=docker` on the agent.",
      },
      {
        title: "Set the right limits",
        text: "**Sizing** compares each container's highest CPU and memory use in the range with its limits and suggests a limit with a third to spare. Pick a range that covers your busiest hours; it needs about a day of samples.",
      },
      {
        title: "See what is inside",
        text: "A container's page lists its processes, command, mounts, networks and environment variable names (never their values), and its image: size, age, whether its tag has a newer image, and known vulnerabilities in its Debian, Ubuntu or Alpine packages. The agent looks at each image once a day. `VISIONARY_AGENT_IMAGE_UPDATES=off` stops it asking registries and `VISIONARY_AGENT_IMAGE_PACKAGES=off` stops it reading packages; the lookup on osv.dev is under **Settings**, **Look up vulnerable packages**.",
      },
    ],
  },
  {
    id: "databases",
    group: "System",
    title: "Databases",
    route: "databases",
    intro: "What runs inside your PostgreSQL and MySQL servers right now, who blocks whom, and which statements take the time.",
    steps: [
      {
        title: "Connect databases",
        text: "Create a monitoring user (`GRANT pg_monitor` on PostgreSQL; `PROCESS` and `SELECT ON performance_schema.*` on MySQL), then choose **Add database**, pick the agent host and paste its URL, for example `postgres://visionary:…@localhost:5432/app`. Add as many as you like; **Connections** shows each one with whether the agent is reading it, its host, address and last report, and what is wrong when it can't. The **agent** connects, from the machine it runs on, so the database needs no public address, but the URL must work from that machine: `localhost` or a unix socket (`?socket=…`) when the agent is on the database server, a private address from another machine, or a service name when the agent shares its Docker network. Inside a container `localhost` is the container itself. Passwords are stored encrypted and never shown again. You can also set `VISIONARY_AGENT_DATABASES` on the agent. **Help** has the full grants. Values in statements are replaced with `?` before they leave the agent.",
      },
      {
        title: "Find and fix errors",
        text: "**Errors** gathers failed queries from your apps, database errors in your app logs and the database server's own error log, and groups repeats into one row. Filter by kind (migration, missing table or column, type, constraint, syntax, permission, lock, timeout, connection) or source, and each row shows where it happened, when across the range, and how often. Open a row for what usually fixes it, when it happened, a split by service, database and source, the failing statement and the latest occurrences. To include the server's own log, set its path under **Add database**; MySQL is found automatically.",
      },
      {
        title: "Find what is stuck",
        text: "**Running now** lists every session running a statement or idle in a transaction, longest first. Click a row to open the full statement, who ran it, what it waits on and how long it has run. When sessions wait on a lock, **Blocking** shows the chain: the session with the lock icon holds what the ones under it wait for. Alerts has presets for a query running over 5 minutes, sessions blocked on locks, idle transactions and connections near the limit.",
      },
      {
        title: "Find the expensive statements",
        text: "**Top statements by time** ranks statements by the time they took in the range, with calls, mean, rows and a trend. **Open in Query Viewer** shows the same statement as your services ran it, with its routes, slowest calls and plan.",
      },
    ],
  },
  {
    id: "metrics",
    group: "System",
    title: "Metrics",
    route: "metrics",
    intro: "Your own numbers: orders placed, queue depth, checkout time. Record them in code, with OpenTelemetry or from Prometheus, then chart, compare and alert on them.",
    shot: "metrics",
    caption: "checkout_ms at p95, grouped by method, over the last 24 hours.",
    steps: [
      {
        title: "Record a metric",
        text: "In Go, `visionary.Counter(\"orders_placed\", \"region\", \"eu\").Add(1)`, `visionary.Gauge(...).Set(v)` or `visionary.Histogram(...).Observe(v)`. Prometheus sends to `/api/v1/write` with a server key; OpenTelemetry metrics arrive on their own. **Help** has the snippets.",
      },
      {
        title: "Chart it",
        text: "Pick the metric in the list. **Aggregation** says how readings combine: **Sum** or **Rate per second** for counters, **Average** or **Max** for gauges, **p95** for histograms. **Group by** splits the chart by a label, the service or the instance.",
      },
      {
        title: "Narrow it",
        text: "Choose a label and a value, then **Filter**; remove a filter with its ×. **Service** in the top bar keeps one service. The address keeps the whole view, so copy it to share.",
      },
      {
        title: "Keep it and alert on it",
        text: "**Add to dashboard** on the chart puts it on a dashboard as it is. In **Alerts**, a rule on **Custom metric** watches the same numbers over its window, per label value when grouped.",
      },
      {
        title: "Query with PromQL",
        text: "Switch the top bar to **PromQL** and write a query, e.g. `sum by (route) (rate(visionary_http_requests_total[5m]))`. **Tab** completes metric names, functions, labels and values; **Ctrl+Enter** runs it. An error points at the character it is about. On a long range a chart point covers a whole bucket, so `[5m]` reads the bucket's span rather than its last five minutes. Your own metrics keep their names; Visionary's requests, spans, errors and system readings are `visionary_*` series. **Add to dashboard** keeps the query, a dashboard's **Add panel → PromQL** writes one there, and an alert on **PromQL expression** fires per series it returns.",
        shot: "metrics-promql",
        caption: "A PromQL query: orders per second by region.",
      },
      {
        title: "Use Visionary in Grafana",
        text: "Create a key with the **Read** scope in **Settings → API keys**. In Grafana add a **Prometheus** data source with this server's address followed by `/api/prom` as its URL, **Basic authentication** with any user name and the key as password, then **Save & test**. Grafana's metric browser lists the same names; other clients send the key as `Authorization: Bearer`. **Help** has a provisioning file.",
      },
    ],
  },
  {
    id: "jobs",
    group: "Background",
    title: "Jobs",
    route: "jobs",
    intro: "Every background job run: what failed, what was retried or gave up, how long runs take and how long they waited in the queue.",
    shot: "jobs",
    caption: "Six jobs over a day; the report job fails most, so it sorts first.",
    steps: [
      {
        title: "Record your jobs",
        text: "Wrap each job in the SDK's job helper, or add the hook for Celery, RQ, Sidekiq, ActiveJob, BullMQ, Spring, Hangfire or asynq. **Help** has each language's code. Queries and calls inside a job become its spans, so a run opens as its own trace.",
      },
      {
        title: "Find what is failing",
        text: "Jobs with failures sort first. **Failed** counts every failed attempt, retried or not; **Gave up** counts runs that failed on their last attempt, where the work never happened. When the last run failed, the row says when the job last succeeded.",
      },
      {
        title: "Open a job",
        text: "Click a job for its runs by outcome and its p50 and p95 duration over the range, **Why it failed** with each error and how often it happened, and its latest runs with the attempt, how long each waited and on which worker. **Trace** opens a run with its queries and calls.",
        shot: "jobs-run",
        caption: "One job: outcomes, durations, the error behind its failures and its latest runs.",
      },
      {
        title: "Spot too few workers",
        text: "**Wait p95** is the time from being queued to starting. Waits that grow while durations stay flat mean the workers can't keep up; check the queue on **Queues**.",
      },
    ],
  },
  {
    id: "queues",
    group: "Background",
    title: "Queues",
    route: "queues",
    intro: "Your message brokers' health and every queue's depth, consumers and rates: RabbitMQ, Redis-backed queues and Kafka consumer lag.",
    shot: "queues",
    caption: "Three brokers; four queues need attention and sort first.",
    steps: [
      {
        title: "Connect a broker",
        text: "Give the host agent a read-only user's URL in `VISIONARY_AGENT_QUEUES`, for example `rabbitmq://monitor:…@mq:15672?name=orders`, `redis://redis:6379?name=jobs` or `kafka://k1:9092,k2:9092?name=events`. In Redis it finds Sidekiq, BullMQ, RQ and Celery queues and streams' consumer groups by their keys; in Kafka every consumer group is a queue with its lag. **Help** has the users and options.",
      },
      {
        title: "Read a queue",
        text: "**Waiting** is messages not yet delivered (Kafka: the consumer group's lag) with its trend over the range beside it, **Trend** is how fast it grows or shrinks now, **In progress** is delivered but not acknowledged, **Oldest** is how long the head message has waited and **Empties in** is when it will be empty at its current pace.",
      },
      {
        title: "Find the queues in trouble",
        text: "Flags mark queues with messages and no consumers, queues growing fast, old messages, dead letters and Kafka groups far behind; flagged queues sort first. **Needs attention** shows only them, **Find a queue** searches by name and the broker list narrows to one broker.",
      },
      {
        title: "Open a queue",
        text: "Click a queue for what each flag means and what to do, its messages, rates in and out, consumers and oldest message over the range, and the jobs that ran from it, when your jobs pass their queue to the SDK. The time range in the top bar sets how far back.",
        shot: "queues-queue",
        caption: "A queue with no consumers: messages pile up and age.",
      },
      {
        title: "Check a broker",
        text: "Click a broker card for the share of reads that reached it, its connections and memory over the range, and its queues; click one of them to open it.",
        shot: "queues-broker",
        caption: "A RabbitMQ broker over the last day.",
      },
    ],
  },
  {
    id: "cron",
    group: "Background",
    title: "Cron",
    route: "cron",
    intro: "Whether each scheduled job, backup or task ran on time and succeeded.",
    shot: "cron",
    caption: "Two jobs on time and one that reported a failure.",
    steps: [
      {
        title: "Add a cron monitor",
        text: "**New cron monitor** asks how the job reports, its schedule (every N minutes or a cron expression in its time zone) and a grace time. If your services record the job with an SDK's job helper, pick **Its runs are recorded** and the job's name: every run counts, and one that fails for good marks the monitor down with its error. Otherwise call the monitor's secret URL from the job: `/start` before it runs, and the exit code or `/fail` after. They are Uptime heartbeat checks, so they alert and open incidents like any check.",
        shot: "cron-form",
        caption: "A new cron monitor: the schedule, the grace time and who hears when it is late.",
      },
      {
        title: "Read a monitor",
        text: "Each row shows the schedule, the last 90 days and the last ping. **Down** means a ping was late past its grace time, the job pinged `/fail` or a non-zero exit code, or a `/start` did not finish in time; the reason is under the last ping. Click a row for every ping and its incidents.",
      },
    ],
  },
  {
    id: "uptime",
    group: "Reliability",
    title: "Uptime",
    route: "uptime",
    intro: "Checks this server runs on a schedule against your endpoints, APIs, ports, DNS names, hosts and certificates, or through your pages in a headless browser, and heartbeats your jobs send, with incidents and a public status page.",
    shot: "uptime",
    steps: [
      {
        title: "Add a check",
        text: "Click **New check** and pick its kind; each says what it does. For **HTTP**, give it a name and URL; set the expected status, text the body must contain, how often to check, the timeout and **Degraded above** for slow answers. Under **Alerts when it goes down**, keep **The rule for every check** or give it its own settings.",
        shot: "uptime-form",
        caption: "A new check: what to call, what counts as up, and who hears when it is down.",
      },
      {
        title: "Script a browser check",
        text: "In **New check**, pick **Browser steps**. Start with **Go to URL**, or **Import from Chrome Recorder** with a recording exported as JSON from Chrome DevTools, then add steps: click by CSS selector or visible text, type into a field, press a key, choose an option, wait for an element, text or the next page, and check text, the URL or an element count. More steps read a value into `{{var.NAME}}`, hover, drag, upload a file (added under **Files**), switch into an iframe, set a cookie or storage, and grant a permission. Put passwords under **Secrets** and type them as `{{secret.NAME}}`. **Device** picks the screen: desktop, laptop, tablet, phone or a custom size. Under **Performance limits**, a run fails above a limit on LCP, CLS, TTFB or total time and is degraded above a warning; each step can have its own time limit. The server needs Chrome, Chromium or Edge; the form says which one it uses, or how to install one.",
        shot: "uptime-browser",
        caption: "A browser check: each step's result, timings and Web Vitals.",
      },
      {
        title: "Chain API requests",
        text: "Pick **API steps** to run requests in order. In each, set the method, URL, headers and body, add **Assertions** on the status, a JSON path, a header, the body or the response time, and **Save a value** (such as `$.data.token`) to use later as `{{var.token}}`. Secrets go under **Secrets** as `{{secret.NAME}}`.",
      },
      {
        title: "Watch ports, DNS, pings and certificates",
        text: "Pick **TCP port** for a host and port, optionally with text to send and expect; **DNS** for a name and record type, optionally the answers it must contain or equal and the server to ask; **Ping** for a host, the packets to send and the loss allowed; **Certificate** for a host whose TLS certificate must be valid and trusted, with the days left under which it is degraded or down.",
      },
      {
        title: "Add a heartbeat for a job",
        text: "Pick **Heartbeat**, then how often the job runs (a period, or a cron expression and time zone) and a grace time. Save, open the check and copy its URL into the job: call it when the job succeeds, add `/start` before it to time it and `/fail` or the exit code after it to report failures. The check shows the last ping, when the next is due and each ping.",
      },
      {
        title: "Run checks from more places",
        text: "Open **Locations** and click **Add location**; copy the key it shows once and start the host agent with it and `VISIONARY_AGENT_LOCATION` on a machine elsewhere (a VPS in another region, or inside a private network). Then, in a check's form, tick it under **Runs from** next to **server**, and pick **Down when**: any, most or every location fails. The Locations tab shows each location's last report, version, whether it can run browser checks and how many checks it runs; one that stops reporting is marked stale and left out.",
      },
      {
        title: "Watch the list",
        text: "Each row shows its state, its kind and target, the last 90 days, uptime and response time over 24 hours, and a dot per location for checks that run from several. The row buttons run a check now, pause it or edit it. Give checks **Tags** in their form (`smoke`, `checkout`) to group them; the **Tag** menu above the list shows one group.",
      },
      {
        title: "Open a check",
        text: "Click a check for uptime over 24 hours to 90 days, response time, where the time goes (DNS, connect, TLS, first byte), its certificate, incidents and recent results. A check with several locations adds **By location**, each location's uptime and response time in its own color, a location filter on the results, and which locations each incident failed in. A browser check shows Web Vitals, each step's time and failures, and its runs; click a run for its steps (with a screenshot after each when **Screenshot every step** is on), the screenshot of a failure, console errors, its requests as a waterfall with **Download HAR**, and **Open trace** for what your backend did during it. An API check lists its runs; click one for each request. Ping checks chart round trips and loss, DNS checks show their answers, certificate checks the certificate, and heartbeats their URL and pings.",
        shot: "uptime-detail",
        caption: "One check: response time split into its phases, and its incidents.",
      },
      {
        title: "Run checks from CI",
        text: "Create a key with the **CI** scope in **Settings → API keys**; it can only run checks and report tests. In your pipeline, after the deploy, use the `styropyr0/Visionary/.github/actions/run-checks` action (or the `visionary-checks` CLI) with a tag: it runs those checks once, now, prints each result, can write JUnit XML and fails the job when one fails. Pass `url-override` to run them against a preview deployment; those results stay with the run and never count toward uptime. Runs appear under **Runs from CI** below the list, and on the **CI** page beside the pipeline of the same commit. **Run a tag** starts one from here.",
      },
      {
        title: "Report Playwright tests",
        text: "Add `visionary-playwright-reporter` to your Playwright config with a CI-scope key, and run your tests as usual: in CI, a scheduled workflow, or your own host. Each test becomes a **Playwright test** check with its runs, steps, screenshot, trace and the trace id it sent. This server never runs your test code. Set **Expect a run** in the check's form: without a run for that long the check is **stale** and counts as down. Pick **Playwright test** in **New check** to declare one, so it alerts before its first run.",
      },
      {
        title: "Publish a status page",
        text: "Tick **Show on the public status page** on the checks you want public, then switch on **Public status page** in **Settings → Status page**. **Status page** in the top bar opens it.",
      },
    ],
  },
  {
    id: "alerts",
    group: "Reliability",
    title: "Alerts",
    route: "alerts",
    intro: "Rules that watch any metric and tell the right people, with acknowledgements, escalation and silences.",
    shot: "alerts",
    caption: "Rules, firing and quiet, with their last value and recent trend.",
    steps: [
      {
        title: "Add where alerts go",
        text: "In **Channels**, **Add channel** and pick Slack, Discord, Microsoft Teams, Google Chat, Webhook, Email, PagerDuty, Opsgenie, Telegram or SMS. **Send test** checks it works. A webhook with a signing secret carries an `X-Visionary-Signature` header to verify.",
        shot: "alerts-channels",
        caption: "Channels, each with a test button and its weekly digest setting.",
      },
      {
        title: "Create a rule",
        text: "Click **New rule** and start from a preset, or a blank rule. Choose a **Threshold**, **Anomaly** or **SLO burn rate** rule, the metric and its scope (route, service, instance…), the condition and window, how long it must hold (**For**), its severity, and the channels to notify. The **Last 24 hours** chart shows when it would have fired.",
        shot: "alerts-rule",
        caption: "A rule open for editing: the preview shows it would fire on today's checkout errors.",
      },
      {
        title: "Fine-tune it",
        text: "Under **When data stops, flapping and resolving**, decide what missing data means and whether to say when it resolves. **Escalation** adds channels after a delay, **Message** sets the title and mentions, and **Depends on** holds it back while another rule fires.",
      },
      {
        title: "Read an SLO",
        text: "**SLOs** shows, for each burn rate rule, the share of good requests over 30 days against its target and how much of the error budget is used; over 100% means the target is missed. The burn rate alert is separate: it fires when the budget is being used too fast right now, so it can be OK while the target is already missed.",
      },
      {
        title: "Acknowledge what you are handling",
        text: "When a rule fires, click its double check mark and **Acknowledge**, with an optional note. Reminders and escalation stop, and the channels that were told hear who took it.",
        shot: "alerts-ack",
        caption: "Acknowledging a firing rule.",
      },
      {
        title: "Mute or silence",
        text: "The bell mutes one rule for 30 minutes to a week. For planned work, **Silences** → **New silence** holds back notifications in a maintenance window or in weekly quiet hours, by severity, rule or label.",
        shot: "alerts-silences",
        caption: "A weekly quiet window for warnings.",
      },
      {
        title: "Check what was sent",
        text: "**Activity** lists every firing and resolve with what each channel was told, and whether delivery worked or is being retried. **CSV** downloads it.",
        shot: "alerts-activity",
        caption: "Activity: what fired, and each channel's delivery.",
      },
      {
        title: "Get a weekly digest",
        text: "**Digest** previews this week's summary of traffic, latency, alerts, errors and uptime. Under **Delivery**, pick the channels, weekday and hour, or **Send now**. Email and Telegram channels also get the digest as a PDF, and **PDF** downloads it.",
      },
    ],
  },
  {
    id: "incidents",
    group: "Reliability",
    title: "Incidents",
    route: "incidents",
    intro: "When something is broken for users, declare an incident: one place for who is on it, what is known, what was said, and afterwards what to change.",
    shot: "incidents",
    caption: "Open and resolved incidents with their severity, time to resolve and owner.",
    steps: [
      {
        title: "Declare it",
        text: "Click **Declare incident** on this page, or on a firing rule in **Alerts**, a check in **Uptime**, an issue in **Errors** or a line in **Logs**, which fills in the title, severity, services and start time and links the source. Pick **SEV1** (critical) to **SEV4** (low), name the commander, and tick the channels to tell.",
      },
      {
        title: "Assign the roles",
        text: "Under **Responders**, **Take command** makes you the incident commander; **Assign** adds a communications or operations lead, a scribe or a responder. The commander shows in the list, the notifications and the postmortem.",
      },
      {
        title: "Move it along",
        text: "The steps under the title move it from **Investigating** to **Identified**, **Monitoring** and **Resolved**, each stamped with its time. The tiles show the time to acknowledge, mitigate and resolve.",
      },
      {
        title: "Keep the timeline",
        text: "Add a **Note** with a link to a chart, request or trace as you go. Linked alerts firing and resolving, linked checks failing and recovering, and deploys of the affected services appear on their own; untick them to see only what people wrote.",
        shot: "incident",
        caption: "A resolved SEV1: its status steps, times, responders and timeline.",
      },
      {
        title: "Tell people",
        text: "Switch to **Status update**, write what is affected and what happens next, optionally move the status, and pick the channels and the **Status page**. Each channel's delivery shows on the update.",
      },
      {
        title: "Write the postmortem",
        text: "On **Postmortem**, **Draft it** fills the summary, impact and timeline from the data, and with the AI analyst on also the root cause, lessons and action items. Edit it, give each action item an owner and tick it off when done, and **Download Markdown** for your wiki.",
        shot: "incident-postmortem",
        caption: "The postmortem drafted from the timeline, with action items.",
      },
    ],
  },
  {
    id: "ci",
    group: "Reliability",
    title: "CI",
    route: "ci",
    intro: "Your pipelines and tests next to what they shipped: which workflows fail and why, what is slow, which tests are flaky, and how a deploy changed latency and errors.",
    shot: "ci",
    caption: "Pipelines by workflow and branch: success rate, duration and queue time.",
    steps: [
      {
        title: "Connect GitHub Actions",
        text: "In **Settings → Server → CI**, save a long random **GitHub webhook secret**. In the GitHub repository (or organization), open **Settings → Webhooks → Add webhook**: payload URL `https://<this server>/api/ingest/ci/github?service=<service>`, content type `application/json`, the same secret, and under **Let me select individual events** tick **Workflow runs** and **Workflow jobs**. GitHub's **Recent Deliveries** should answer 202; a 401 means the secrets differ.",
      },
      {
        title: "Upload test results",
        text: "Create a **server** key in **Settings → API keys** and save it as the repository secret `VISIONARY_KEY`. After the step that runs your tests, add the step from **Help → Upload test results**: it posts the JUnit XML with the run's id, branch and commit, even when the tests failed.",
      },
      {
        title: "Other CI systems",
        text: "GitLab, CircleCI, Buildkite or Jenkins post each run to `/api/ingest/ci/runs` with a server key whenever it changes, and JUnit to `/api/ingest/ci/junit` with the same `provider`, `repo` and `run_id`. **Help** has both requests.",
      },
      {
        title: "Read the pipelines",
        text: "**Pipelines** shows runs by outcome, the success rate of the busiest workflows and p50, p95 and queue time over the range, then each workflow per branch, the slowest jobs and the jobs failing most. **Workflow**, **Branch** and **Service** in the top bar narrow everything.",
      },
      {
        title: "Open a run",
        text: "Click a run for its jobs on a timeline, hatched while they waited for a runner; open a job for its steps. Below are its failed tests with their messages (**Flaky** marks known flaky ones), the slowest tests, and under **Deployed as** each release of its commit with requests, p95, 5xx rate and exceptions in the hour before and after.",
        shot: "ci-run",
        caption: "One run: its jobs on a timeline and its tests.",
      },
      {
        title: "Find flaky and slow tests",
        text: "**Tests** lists failures by test, the slowest tests and the ones getting slower; **Flaky** ranks flaky tests by score, with their last results and **New** on those first seen in the range. Click a test for its history across branches and commits.",
        shot: "ci-flaky",
        caption: "Tests that passed and failed on the same commit, with a flakiness score.",
      },
      {
        title: "Alert on it",
        text: "In **Alerts → New rule**, the **CI** group has the pipeline failure rate (per workflow), p95 duration, job queue time and new flaky tests, with presets to start from.",
      },
    ],
  },
  {
    id: "access",
    group: "Security",
    title: "Access",
    route: "access",
    intro: "Keep countries out of Visionary, a machine or a container, or let only some in, without locking yourself out.",
    steps: [
      {
        title: "Start a rule",
        text: "**New rule** opens a side panel; **Change** on a rule's card opens the same panel for that rule. Under **Applies to** pick **Visionary itself**, a **Machine** or one of its **Containers**: each can have one rule. Machines and containers need the host agent on Linux with nftables, or ipset and iptables. In a container the agent also needs `--net=host --cap-add NET_ADMIN`.",
      },
      {
        title: "Choose the countries",
        text: "Click them on the globe or map, or tick them in **Countries**; a continent's button adds or removes all of its countries at once, and each chosen country shows as a chip you can remove. **Block these** refuses them, **Allow only these** refuses everyone else. Your own country is outlined.",
      },
      {
        title: "Or draw an area",
        text: "**Draw areas** above the map switches from countries to a map you draw on: click the corners of an area, or drag out a circle. Use it for a state or a group of cities, and draw generously, since cities are often placed wrongly. A rule has countries or areas, not both.",
      },
      {
        title: "Decide on the status page",
        text: "For Visionary itself, the switch under **Status page and data collection** chooses between **Open to everyone**, which restricts only the dashboard, and **Follow the rule**, where a refused visitor can't tell there is a server at all.",
      },
      {
        title: "Pause and resume",
        text: "**Pause rules** in the top bar lets everyone connect without losing your rules, and undoes one still on trial. **Resume rules** puts the kept ones back, unless one would now lock you out.",
      },
      {
        title: "Try it",
        text: "**Try an address** in the panel shows what the rule would do with one before anything changes. **Try it for 5 minutes** puts the rule in force with a clock. For a machine, open a **new** SSH session now, since open ones stay open anyway. Then press **Keep it**. If you do nothing, the rule is undone by itself.",
      },
      {
        title: "Keep your own people and servers in",
        text: "Add offices, VPNs, and servers of yours in a blocked country to **Always allowed**. Admins' recent addresses and your agents are added by themselves.",
      },
      {
        title: "Check an address and see what changed",
        text: "**Check an address** tests one address against every rule in force and says which rules block it and why: use it when someone can't get in. **History** lists every rule tried, kept, undone or removed and every pause, with who did it.",
      },
      {
        title: "Stay silent behind a proxy",
        text: "Visionary gives a blocked country no answer at all. A proxy in front of it would answer with its own error page: **Help** on the page has the setting that stops that.",
      },
      {
        title: "If you are locked out anyway",
        text: "On the machine, stop the agent and run `sudo visionary-agent -firewall-clear`. For Visionary itself, set `VISIONARY_ACCESS_RULES=false` and restart it, or open it on the server through an SSH tunnel.",
      },
    ],
  },
  {
    id: "security",
    group: "Security",
    title: "Security",
    route: "security",
    intro: "Attacks and account takeovers found in your request log, events from your machines, and who changed what in Visionary, with what to do about each.",
    shot: "security",
    caption: "What needs you over the last 30 days: what got through and what is badly exposed, each with what to do.",
    steps: [
      {
        title: "Start with what needs you",
        text: "The top of the **Overview** says how many things need you: incidents that got through and are still open, and anything badly exposed. It always looks at the last 30 days, whatever time range is picked, and is kept up to date in the background so it opens straight away. Each one is a row with what to do about it: click an incident for the details, or an exposed item for how to fix it. **Posture** lists every weak spot by area; click one there for its fix. When nothing needs you it says so, with how many attacks failed, were blocked or were only background scanning.",
      },
      {
        title: "Read an incident",
        text: "**Incidents** groups findings by the address, account or host behind them and says whether it **Got through** (Visionary saw it work: a probe answered 2xx, a sign-in after the failed ones, an SSH login after a brute force), was **Blocked**, or was only **Tried**. Open one for why it counts, what to do, and the findings behind it.",
        shot: "security-incident",
        caption: "An SSH brute force that ended in a login, with what to do and the findings behind it.",
      },
      {
        title: "Block an address",
        text: "**Block an address** under **Blocked addresses**, or **Block** on an incident, finding or address, opens a window to pick where: the **Host firewall** on every host or some of them (through the host agent), **Your apps** (every server SDK answers it 403), or both, and for how long. A reason is required; it is kept with the block and in the audit log. **Blocked addresses** lists every block, until when (or **until someone unblocks it** for ones that stay), and whether each host has applied the list.",
        shot: "security-block",
        caption: "Blocking an address in the firewall of one host and in every app, with the reason.",
      },
      {
        title: "Record sign-in attempts",
        text: "In your login handler, call the SDK's **LoginAttempt** (Go), **loginAttempt** (Node, Java), **login_attempt** (Python, Ruby) or **LoginAttempt** (.NET) with the email or username typed. Without it Security counts failed sign-ins per address only; with it, it can tell one address trying many accounts, many addresses trying one account, and someone signed in as one user trying another's password.",
      },
      {
        title: "Review findings",
        text: "**Findings** lists what the detectors found. Filter by source (**API detectors**, **Host agent**, **Visionary itself**), kind, severity, status, host or IP. The **Status** column shows what's been looked at. Under **Tuning**, **Not flagged** lists what the detectors skip (**Add** skips an address or account) and **Threat intelligence** shows the databases and blocklists in use.",
      },
      {
        title: "Open and triage a finding",
        text: "Click a finding for its details and everything around it: requests, security and host events, sudo after an SSH login, logs and audit entries. Mark it **Acknowledged**, **Resolved** or **False positive** and add a note, so the team knows who looked at it. **Everything from this IP** shows all the address did; **Investigate** asks the analyst.",
        shot: "security-finding",
        caption: "An SSH brute force, with the login and sudo commands that followed it.",
      },
      {
        title: "Look up an account or an address",
        text: "**Account timeline** on a finding shows that account's sign-ins with place and device, its findings, and where it signed in from before. **About this IP** shows where an address is, who runs it, which blocklists name it, and what else it did this week.",
      },
      {
        title: "Act on a finding",
        text: "**Block IP** opens the block window (see **Block an address**). It and **End sessions** also POST a signed JSON call to the **Action webhook** in **Settings → Server → Response**, when one is set, for your own firewall, gateway or app to act on: `{\"action\": \"block_ip\", \"ip\": \"…\", \"finding\": {…}}` or `{\"action\": \"end_sessions\", \"account\": \"…\"}`, signed with HMAC-SHA256 in **X-Visionary-Signature**. **Ignore this IP** makes every detector skip the address, for your own monitors.",
      },
      {
        title: "Stop a false alarm",
        text: "**Alert on this** opens a new alert rule for findings like it (same kind, at least its severity, its host), ready to point at your channels, so you hear about the next one without watching the page. **Don't flag this again** stops that kind of finding for the IP or the account, forever or for a while, and marks the finding a false positive. **Not flagged** lists these rules; add one there by hand or remove one to start flagging again.",
      },
      {
        title: "See where attacks come from and what they hit",
        text: "**Attacks** shows a flow from the country an attack came from, through its OWASP API Security Top 10 category, to the route it hit, and a map of where the attacks started. Pick a category above the flow to keep only its attacks in both. Findings from hosts and from Visionary's own audit log have no category and are left out. It needs a location database; the page offers to set one when there is none.",
      },
      {
        title: "Turn on detection rules",
        text: "**Rules** has a library of ready-made rules, each tagged with its MITRE ATT&CK tactic and technique and, for attacks on your API, its OWASP API Security Top 10 category: brute force and credential stuffing, failed logins then a success, a sign-in from a new country, an admin from a new IP, spikes in 401 and 403, path traversal and SQL injection in paths, mass exports, secrets in logs, SSH failures then a login, sudo by a new user, new SSH keys, new API keys and more. **Turn on** runs one as it is; **Customize** opens it to change first.",
        shot: "security-rules",
        caption: "Detection rules and the library of templates, tagged with MITRE ATT&CK and OWASP.",
      },
      {
        title: "Write your own rule",
        text: "**New rule** picks what to read (**Requests**, **App logs** with the Logs search syntax, **Security events** from the host agent and detectors, or **Visionary audit log**), what to match, and the logic: **Threshold** (a count, or a number of different values, at or over N in the window per group), **New value** (a value a group hasn't had in its learning period, such as a new country for a user), **Sequence** (N of one thing, then another, by the same group within the window) or **Anomaly** (a group far above its usual count). Group by up to three fields such as `ip`, `user` or `host`. **Test against the last 24 hours** shows what it would have raised before you save. Pick channels under **Notify** to hear about new signals, or alert on Security findings with source `rule`.",
      },
      {
        title: "Investigate a signal",
        text: "**Signals** lists what the rules found, with the same filters and triage as findings. Open one for the rule, its MITRE and OWASP tags (with the CWE), the group's values with links to their requests, logs and account timeline, and every matched event around it, each linked to its request's logs and trace. **Suppress** on a value adds it to the rule's suppressions, so that IP or user stops raising it for as long as you choose.",
        shot: "security-signals",
        caption: "Signals raised by the rules, newest first.",
      },
      {
        title: "Limit and block requests",
        text: "**Rate limits** holds rules every server SDK enforces in its middleware, before your handler runs. **New rule** picks an action: **Limit** (requests per window per **Counted per**: client IP, user, role, country, everyone together, a request header, a query parameter or an app attribute; over it, 429 with Retry-After), **Block** (403 for every match: blocklists of IPs and CIDR ranges, or countries) or **Allow** (exempt matches from the rules below it). Narrow it by methods, path globs such as `/api/export*`, IPs and ranges, countries, services and conditions such as `header:X-Plan is free`. **Different limits by** gives each value its own limit, for example plan `free` 60 and `pro` 600 a minute. Pick **Sliding window**, **Fixed window** or **Token bucket** with a burst, and optionally a custom status and body.",
      },
      {
        title: "Try a limit before enforcing it",
        text: "New rules start in **Monitor only**: they refuse nothing and record what they would have refused, shown as **Would refuse** and on the rule's row. Switch to **Enforce** once the numbers look right. Order matters, first rule first; move rules with the arrows, and turn one off with its power button. **From Route limits** turns the detector's Route limits into rules in one click.",
      },
      {
        title: "Limit by user or plan",
        text: "Rules that use the user, role or an app attribute run only where your service calls the SDK's user check after setting the user: **RateLimited** (Go), **rateLimited** (Node), **check_rate_limit** (Python), **check_rate_limit!** (Ruby), **checkRateLimit** (Java) or **RateLimitedAsync** (.NET), passing attributes such as the plan. **Help** on the Security page has the line for each language.",
      },
      {
        title: "See what was refused",
        text: "Below the rules, tiles and a chart count what was limited, blocked and would have been, over the time range, with the most refused clients (place and network when a location database is set) and the latest rows. An IP refused often becomes a **rate_limited** finding (tune it with **Rate-limited requests from one IP** in **Settings → Server → Security detectors**), so security alerts can fire on it. **Client IP and country** sets the header with the real client IP behind your proxy, the CDN headers the country is read from, and a switch for all enforcement.",
      },
      {
        title: "Add places and blocklists",
        text: "In **Settings → Server → Threat intelligence**, **Location database** puts places on findings and runs the new-location and impossible-travel checks, and **Network database** names who runs each address. Both download GeoLite2 files from GitHub unless you set your own `.mmdb` file or clear them. Each takes a path on the server or a URL: a URL is downloaded into a private folder on the server (`VISIONARY_DATA_DIR/geoip`, else the user cache folder), checked before it is used, refreshed daily, and deleted when you change or clear it; a wrong or damaged download never replaces a working file. **Blocklist feeds** takes URLs of IP lists, such as `https://check.torproject.org/torbulkexitlist`; findings from listed addresses go up one level. **Threat intelligence** on the Security page shows whether they loaded.",
      },
      {
        title: "Protect Visionary itself",
        text: "**Settings → Server → Proxy and access → Allow Visionary only from** limits the dashboard to your addresses. SDKs, OpenTelemetry, the host agent and the status page keep working. To choose countries or draw areas on a map instead, use **Access**.",
      },
      {
        title: "Export the audit log",
        text: "Admins find **Audit export** at the bottom of the page: **Export the range shown** downloads a signed file where each line hashes the one before. **Check an export** says whether a file is intact, or which line was changed or removed.",
      },
      {
        title: "Tune or share",
        text: "**Settings → Server** has a group per area: **Security detectors**, **Account takeover**, **API abuse**, **Threat intelligence** and **Response**. **Route limits** there sets per-minute limits for routes such as `POST /api/export* 10`. **Report** makes a printable summary of the range: a verdict, recommended actions and the top findings, IPs and paths. **Download PDF** saves a fuller A4 report in your time zone: what to do first, which incidents got through, open weaknesses, changes since the period before, where attacks came from and what Visionary could not see. **Print** prints this page instead.",
      },
    ],
  },
  {
    id: "explore",
    group: "Analysis",
    title: "Explore",
    route: "explore",
    intro: "Ask a question about your data in plain words and get an answer with charts.",
    shot: "explore",
    caption: "Explore before a model provider is set up: it says where to choose one.",
    steps: [
      {
        title: "Turn the analyst on",
        text: "An admin picks a **Provider** in **Settings → Server → AI analyst** (OpenAI, Anthropic, Google Gemini, Azure OpenAI, Ollama, OpenRouter, Groq, Mistral, DeepSeek, Together AI, LM Studio, vLLM or another OpenAI-compatible API), adds its API key and saves; **Test connection** checks it first. Until then the question box is off; dashboards and saved panels still work.",
      },
      {
        title: "Ask",
        text: "Type a question such as “why did checkout get slower yesterday?” and press Enter, or pick a suggestion. Shift+Enter adds a new line.",
      },
      {
        title: "Check the working",
        text: "**Investigated with N queries** expands to every SQL query the analyst ran and the rows it got back. The analyst only reads; it cannot change your data.",
      },
      {
        title: "Keep a chart",
        text: "The bookmark on a chart saves it to **Saved panels**; the grid icon saves it and puts it straight on a dashboard. Past analyses stay under **Recent**, in this browser.",
      },
    ],
  },
  {
    id: "applogs",
    group: "Analysis",
    title: "Logs",
    route: "applogs",
    intro: "Every line your services log, from the SDKs, OpenTelemetry, shippers, syslog and the host agent, linked to the request that wrote it.",
    shot: "applogs",
    steps: [
      {
        title: "Send logs",
        text: "In an SDK, route your logger to Visionary (the **Help** button on the page has each language's line); or point OpenTelemetry, Fluent Bit, Vector, Filebeat, Logstash or Promtail at this server with a server key; or set `VISIONARY_AGENT_LOGS` on the host agent. Info and above is kept; a failed or slow request also keeps its debug lines.",
      },
      {
        title: "Catch everything, not just what the app logs",
        text: "The SDK only sees what your code logs while it runs. To also keep crashes, panics, startup failures and other programs' output, collect from outside the app: the host agent with `VISIONARY_AGENT_LOGS=journald,docker,/var/log/myapp/*.log` (the systemd journal, every container's output, any files, followed through rotation), a shipper or a node-level DaemonSet in Kubernetes, your platform's log drain pointed at `/loki/api/v1/push` or `/api/ingest/logs`, or the syslog receiver in **Settings → Logs**. These lines go to Logs only; they never become requests or queries.",
      },
      {
        title: "Collect nginx or Apache logs",
        text: "On the machine, `VISIONARY_AGENT_LOGS=/var/log/nginx/*.log`; in Docker, `docker` (the official image writes to its output); or, with no agent, `access_log syslog:server=<this server>:<port>,tag=nginx combined;` once the syslog receiver is on. Lines in the standard `combined` format are read into `client.ip`, `http.method`, `http.path`, `http.status`, `http.bytes`, `http.referer` and `user_agent`, with 5xx as errors and 4xx as warnings, so `http.status:>=500` finds failures. Error-log lines and a custom `log_format` need a parse rule in **Settings → Logs**, or switch nginx to a JSON `log_format`, which is read without one.",
      },
      {
        title: "Search",
        text: "Type words to match the message, `field:value` for a column or a field (`service:api`, `order_id:42`), `level:error+` for errors and worse, `route:/checkout` or `status:5xx` for lines of those requests, `-word` to leave out, `OR` between alternatives and `/regex/`. The **?** lists it all. With the analyst on, **Ask** turns a question into a search and **Explain** reads the lines for you.",
      },
      {
        title: "Narrow it down",
        text: "Drag across the chart to zoom into a moment; **Zoom out** steps back. Open a field on the left for its top values, then **+** to keep one or **−** to leave it out; the column icon shows the field as a column. **Live tail** streams new lines as they arrive.",
      },
      {
        title: "Open a line",
        text: "Click a line for all its fields, **Lines around it** from the same source, **Open its request** with its calls on a timeline, and **Lines like this**. Editors can **Alert when it happens again**, or keep a service's or a user's debug lines for 15 minutes without a redeploy.",
        shot: "applogs-line",
        caption: "One line: its pattern, the release it first appeared in, and every field.",
      },
      {
        title: "See the patterns",
        text: "**Patterns** groups lines by message with numbers and ids taken out, busiest first, with a trend and the release each first appeared in. **Releases** compares two releases: what one logs that the other doesn't.",
        shot: "applogs-patterns",
        caption: "Lines grouped into messages; New marks those first seen in the range.",
      },
      {
        title: "Keep it lean",
        text: "**Volume** shows where storage goes, by service, source, level and the code line that logs it, and the busy messages nobody reads. **Reduce** adds a drop rule for a chatty line. **Hidden failures** lists errors logged in requests that still answered 2xx.",
        shot: "applogs-volume",
        caption: "Where log volume comes from, down to the line of code.",
      },
      {
        title: "Set what is kept",
        text: "**Settings → Logs** sets the level, the buffer for failed and slow requests, caps, level overrides, drop rules, parse rules for plain text, extra redaction, what viewers may see, the syslog receiver and the archive; services follow it within 30 seconds.",
      },
    ],
  },
  {
    id: "dashboards",
    group: "Analysis",
    title: "Dashboards",
    route: "dashboards",
    intro: "Pages of your own: the panels you care about, arranged on a grid and shared with the team.",
    shot: "dashboards",
    steps: [
      {
        title: "Create one",
        text: "Click **New dashboard**, name it, choose whether it follows the global time range, and tick the variables it offers (**Instance**, **Route**, **Service**).",
      },
      {
        title: "Add and arrange panels",
        text: "In edit mode, **Add panel** offers your saved panels and the built-in ones from API overview, Performance and System. Drag a panel's header to move it and its corner to resize, then **Save**. Charts elsewhere in Visionary have an **Add to dashboard** icon (the grid) that puts them on a dashboard with their filters.",
      },
      {
        title: "Share it",
        text: "The link icon copies a link with the current range and selections. **TV** shows it full screen with a clock beside the title, refreshes on its own and can cycle through dashboards; press Esc to leave.",
      },
    ],
  },
  {
    id: "saved",
    group: "Analysis",
    title: "Saved panels",
    route: "saved",
    intro: "Charts saved from Explore, for the whole team.",
    shot: "saved",
    steps: [
      {
        title: "Reuse a panel",
        text: "**Add to dashboard** puts it on an existing dashboard or a new one. **Inspect query** shows its SQL, and the table icon shows its numbers.",
      },
    ],
  },
  {
    id: "settings",
    group: "General",
    title: "Settings",
    route: "settings",
    intro: "Your own preferences, and the team's: who can sign in, keys, thresholds, data, and how the server behaves.",
    shot: "settings",
    steps: [
      {
        title: "Set your preferences",
        text: "**Preferences** is yours alone: start page, time range, auto-refresh, theme, time zone and clock.",
      },
      {
        title: "Bring in the team",
        text: "**Members & roles** and **Sign-in** decide how people sign in and as what: viewers read, editors change alerts and dashboards, admins change everything. With Visionary accounts, each person can turn on **Two-step sign-in** there, and an admin can turn it off for someone who lost their phone. **Sign-in → Sessions** sets how long people stay signed in.",
      },
      {
        title: "Create keys",
        text: "**API keys** → **Create key**: server keys for OpenTelemetry and the host agent, client keys for browser and mobile apps, read keys for scripts, editor or admin keys for Terraform. A key is shown once.",
      },
      {
        title: "Set targets and retention",
        text: "**Thresholds** sets the Apdex target and SLO, with routes that have their own. **Data** sets the paths that are not logged, how long each kind of data is kept, and deletes data after a preview.",
      },
      {
        title: "Partition busy tables",
        text: "On PostgreSQL, **Data → Time partitioning** splits requests, spans, logs, metrics and frontend events into one partition per day. Retention then drops whole days instead of deleting rows, and charts read only the days they show. Turn it on when the database takes a few million rows a day; below that it changes little. Empty tables convert at once; for a table with rows, **Convert** copies it while writes continue and pauses them only for the final swap, so pick a quiet hour and have room for a second copy.",
      },
      {
        title: "Configure the server",
        text: "**Server** holds the AI analyst's provider and key, proxy and access (with the allow list and two-step requirement), email (SMTP), how often alerts run, ingest keys and limits, the security detectors, threat intelligence and the action webhook, and other switches. A stored secret shows with the eye button, and showing it is recorded in the audit log. Changes reach every server within seconds; a few are marked **After restart**, and once one is saved, **Restart now** at the top applies it in a few seconds.",
      },
      {
        title: "Run several replicas",
        text: "Start two or more servers on the same PostgreSQL, MySQL or D1 database behind a load balancer, with `/api/readyz` as the readiness check. Each background job (alert checks, deliveries, uptime probes, rollups, retention) runs on one replica at a time and moves to another within 40 seconds if that one stops. **Server → Replicas** lists each replica, its version, its last heartbeat and the jobs it holds. **Restart now** restarts only the replica that answered; restart the others from your platform.",
      },
      {
        title: "Tidy the sidebar",
        text: "**Pages** hides pages your team does not use, for everyone. Hidden pages still open from their link.",
      },
    ],
  },
  {
    id: "sso",
    group: "General",
    title: "Single sign-on and SCIM",
    intro:
      "Let people sign in with the account they already have at Google, Microsoft Entra ID, Okta, Auth0, Keycloak or any OpenID Connect or SAML 2.0 provider, and let the provider add and remove them. It all lives in **Settings → Sign-in → Single sign-on**, applies without a restart, and works next to the other ways in.",
    shot: "settings-sso",
    caption: "Settings → Sign-in: the way in, single sign-on providers and SCIM.",
    steps: [
      {
        title: "Keep a way back in",
        text: "Before you start, choose **Accounts** under **How people sign in** and add an admin account for yourself. Its buttons show on the sign-in screen next to the form, so you can still get in if the provider has a bad day. Choose **Single sign-on only** later if you want just the buttons. If you are ever locked out, set `VISIONARY_ENABLE_AUTH=false` on the server and restart it.",
      },
      {
        title: "Add a provider",
        text: "Check the **Public URL** (the address people open Visionary at), click **Add provider**, pick **OpenID Connect** or **SAML 2.0** and leave it switched off. Save once to get the addresses to register at the provider: the **Redirect URL** for OpenID Connect, the **Entity ID and metadata** and **ACS URL** for SAML.",
      },
      {
        title: "Google",
        text: "In Google Cloud Console → APIs & Services → Credentials, create an **OAuth client ID** of type **Web application** and add the Redirect URL. In Visionary pick **Google**, paste the client ID and secret. Google sends no groups: set **Everyone else** to a role and list your Workspace domain under **Allowed email domains**.",
      },
      {
        title: "Microsoft Entra ID",
        text: "In Entra → App registrations, register an app with the Redirect URL as a **Web** platform and create a client secret. The issuer is `https://login.microsoftonline.com/<tenant-id>/v2.0`. For roles, add **App roles** (such as `Visionary.Admin`), assign people to them and map them with the claim `roles`; groups arrive as object IDs in `groups` if you turn on the groups claim. For SAML, create an Enterprise application, upload Visionary's metadata and paste the **App Federation Metadata Url**.",
      },
      {
        title: "Okta",
        text: "Create an **OIDC Web Application** with the Redirect URL as a sign-in redirect URI; the issuer is your Okta domain (or its authorization server). Under **Sign On**, add a **groups** claim (filter, for example, starts with `visionary`) and map those groups. For SAML, create a SAML 2.0 app with the ACS URL as **Single sign-on URL** and the entity ID as **Audience URI**, add a group attribute statement named `groups`, then paste the app's metadata URL.",
      },
      {
        title: "Auth0 and Keycloak",
        text: "**Auth0:** create a **Regular Web Application**, add the Redirect URL to **Allowed Callback URLs**; the issuer is `https://<tenant>.auth0.com/`. Roles need a post-login Action that sets a namespaced claim such as `https://example.com/roles`, which you name as the groups claim. **Keycloak:** create an OpenID Connect client with client authentication on and the Redirect URL as a valid redirect URI; the issuer is `https://<host>/realms/<realm>`. Add a **Group Membership** mapper with the claim `groups` and **Full group path** off.",
      },
      {
        title: "Map groups to roles",
        text: "**Groups and roles** maps the provider's groups to Visionary roles, such as `visionary-admins=admin,engineering=editor`; the highest one wins. **Everyone else** is the role for people in none of them, or **No access** to turn them away. **Allowed email domains** limits who gets in, and **Create accounts** makes an account the first time someone signs in.",
      },
      {
        title: "Test, then switch it on",
        text: "**Test sign-in** opens the provider in a new tab and, instead of signing you in, shows what the provider sent and the role it would give, or exactly what went wrong. When it looks right, switch the provider on and save. Every sign-in, refusal and change is in the audit log.",
      },
      {
        title: "Provision with SCIM",
        text: "Under **API keys**, create a key of scope **SCIM**. At the provider, turn on SCIM provisioning with the **SCIM base URL** from Settings and the key as a bearer token (Okta: **API Token**; Entra: **Secret Token**). People it adds show under **People from single sign-on**; switching someone off at the provider signs them out at once. To take roles from SCIM groups, fill in **Groups and roles** under **Provisioning (SCIM)**.",
      },
    ],
  },
  {
    id: "workspaces",
    group: "General",
    title: "Workspaces",
    intro:
      "Workspaces let each team see only its own services. A workspace names services and members, and the server filters every read for its members: pages, Explore, the analyst, dashboards, alerts, exports and the Prometheus API. Admins always see everything, and with no workspaces everyone does.",
    shot: "settings-workspaces",
    caption: "Two workspaces, each a set of services and its members.",
    steps: [
      {
        title: "Create a workspace",
        text: "In **Settings → Workspaces**, click **New workspace**, name it and list its services, one per line: an exact name such as `checkout`, or a pattern with `*` at the start or end such as `payments-*`. The preview shows which services seen in the last 30 days it matches.",
      },
      {
        title: "Add members",
        text: "Add people, groups and read API keys, each as **Viewer**, **Editor** or **Admin** of the workspace. Groups are what your identity provider sends at sign-in, SCIM group names, or the roles of a delegated sign-in. Inside the workspace that role applies instead of the person's own; a workspace admin manages its members but is never an admin of the whole server.",
      },
      {
        title: "Decide about everyone else",
        text: "**People outside every workspace** see every service, as before, or nothing until you add them to one. Data without a service name, such as rows from older SDKs, is seen only by people who see everything.",
      },
      {
        title: "Give things a workspace",
        text: "Under **What belongs to a workspace**, pick a workspace for alert rules, uptime checks, dashboards and saved log views. A workspace's alert rules watch only its services, and its checks and rules are seen only by its members. What someone creates inside a workspace belongs to it.",
      },
      {
        title: "Switch between workspaces",
        text: "Someone in several workspaces, and every admin, gets a picker under the logo. **All my workspaces** shows them together; picking one narrows every page to its services until you pick again.",
      },
    ],
  },
  {
    id: "config-as-code",
    group: "General",
    title: "Configuration as code",
    intro:
      "Keep alerts, uptime checks and dashboards in git: manage them with Terraform, or move the whole setup between installs as one file from **Settings → Configuration**.",
    shot: "settings-config",
    caption: "Export everything as one file, or preview an import before applying it.",
    steps: [
      {
        title: "Create a key for Terraform",
        text: "In **Settings → API keys**, create a key with the **Editor** scope, or **Admin** if Terraform should manage API keys too. Give it to the provider as `api_key`, or as `VISIONARY_API_KEY`, with this server's address as `url` or `VISIONARY_URL`.",
      },
      {
        title: "Write the configuration",
        text: "Require the provider `styropyr0/visionary`. **Help → Configuration as code** on the Settings page has a starting `main.tf` with a channel, a rule and a check. Resources: `visionary_alert_rule`, `visionary_alert_channel`, `visionary_alert_silence`, `visionary_uptime_check` (HTTP, or a browser check with steps, and its `locations`), `visionary_uptime_location`, `visionary_dashboard` (its panels as JSON, written with `jsonencode([...])`) and `visionary_api_key`. Data sources: `visionary_services` and `visionary_alert_channel`, which finds a channel by name.",
      },
      {
        title: "Plan and apply",
        text: "`terraform plan` shows what would change, `terraform apply` makes it so. Channel URLs and keys, and a new key's secret, are kept in the state as sensitive values; a key's secret is only there for the key Terraform created. A channel's kind can't change, so changing it replaces the channel.",
      },
      {
        title: "Bring in what you already have",
        text: "Take over an existing object with its id, e.g. `terraform import visionary_alert_rule.slow 12`. Ids are in the HTTP API's lists, such as `/api/alerts/rules`. A channel's URL and key are never read back, so set them in the configuration.",
      },
      {
        title: "Export and import a file",
        text: "Without Terraform, **Settings → Configuration → Export** downloads alert rules, channels, silences, uptime checks, saved panels, dashboards, saved log searches and hidden pages as YAML or JSON, matched by name. Secrets stay behind. On the other install, **Import** → **Preview changes** lists what would be created, updated or left unchanged, and why anything is skipped; **Apply** writes it. Importing never deletes.",
      },
    ],
  },
];
