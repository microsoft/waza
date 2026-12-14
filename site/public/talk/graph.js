/* Cracktro graphs: MSAGL-powered layout with a skinnable SVG / WebGL viewer, sized for massive graphs.
 *
 * Layers, each usable on its own (guide: graph.md):
 *   normalize()   loose input ({ nodes, edges } or an edge list) -> a validated graph plus diagnostics; never throws on
 *                 dangling edges or duplicate ids.
 *   layoutSync()  graph -> a plain, serializable layout (`cracktro-graph-layout` v1) using the vendored MSAGL
 *                 (engine/msagl.js, global `msagl`). Pure: no DOM; runs in a Worker, the page or Node (graph/layout.mjs).
 *   layout()      the same in a dedicated Web Worker with cancellation (AbortSignal); MSAGL never runs on the page.
 *                 Precompute layouts offline (graph/layout.mjs) for massive graphs or hosts without Workers.
 *   view()        a pan/zoom viewer built with the Cracktro UI framework (CracktroDeck.h / .s, --ui-* chrome tokens) over a layout: SVG for small graphs, WebGL (SDF nodes, line edges, a culled label
 *                 overlay) for large ones; skins are CSS custom properties (--cg-*) with named presets.
 *   graphKey()    a content key of graph + layout options stored on every layout; isStale() / resolve() reuse a
 *                 precomputed layout (graph/layout.mjs) and fall back to the worker only when it is missing or stale.
 *   slide()       a deck slide around view() with story steps (focus a set of nodes, caption, zoom).
 * Only MSAGL's layout core (@msagl/core) is vendored; its renderers and viewers are not used.
 * MSAGL is always vendored beside this file (engine/msagl.js, written by graph/vendor.mjs); never load it from a CDN.
 *
 * Browser: window.CracktroGraph (classic script). Node: require() for tests and graph/layout.mjs.
 */
(function (root, factory) {
  const api = factory(root);
  if (typeof module === "object" && module.exports) module.exports = api;
  else root.CracktroGraph = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function (root) {
  "use strict";

  const FORMAT = "cracktro-graph-layout";
  const FORMAT_VERSION = 1;
  // Must match MSAGL_VERSION in graph/vendor.mjs (graph.test.mjs checks it against engine/msagl.js).
  const MSAGL_VERSION = "1.1.25";
  const SELF_URL = (() => { try { return root.document?.currentScript?.src || ""; } catch { return ""; } })();
  // MSAGL's own guidance: layered (Sugiyama) layout stops scaling past ~2000 nodes or ~4000 edges.
  const LAYERED_MAX = { nodes: 2000, edges: 4000 };
  // Above this many nodes + edges the viewer switches to WebGL when renderer is "auto".
  const WEBGL_THRESHOLD = 1500;
  const SHAPES = ["box", "round", "ellipse", "circle", "diamond", "point"];
  // The deck's mascot avatars (runtime.js AW_AVATARS, copied into every scaffolded deck): a node's `mascot` names one,
  // and becomes its image, relative to the deck page like aw person nodes.
  const MASCOTS = { mona: "assets/avatars/mona.jpg", ducky: "assets/avatars/ducky.jpg" };
  const ALGORITHMS = ["auto", "layered", "mds", "force"];
  const BUNDLED_MAX = 800;
  const ROUTINGS = ["auto", "sugiyama", "spline", "bundled", "straight", "rectilinear", "none"];
  const DIRECTIONS = { TB: 0, LR: 1, BT: 2, RL: 3 };
  // Okabe-Ito: distinguishable under the common color-vision deficiencies.
  const PALETTE = ["#0072B2", "#E69F00", "#009E73", "#CC79A7", "#56B4E9", "#D55E00", "#F0E442", "#999999"];

  const SKINS = {
    deck: { bg: "transparent", fg: "currentColor", node: "color-mix(in srgb, currentColor 8%, transparent)", stroke: "currentColor", edge: "currentColor", edgeOpacity: 0.45, accent: "var(--c, #58a6ff)", font: "var(--mono, ui-monospace, monospace)", palette: PALETTE },
    blueprint: { bg: "#0b2545", fg: "#e0ecff", node: "#13315c", stroke: "#8db3e2", edge: "#8db3e2", edgeOpacity: 0.55, accent: "#ffd166", font: "var(--mono, ui-monospace, monospace)", palette: ["#8db3e2", "#ffd166", "#06d6a0", "#ef476f", "#c3aed6", "#f4a261", "#e9ecef", "#90be6d"] },
    neon: { bg: "#07060f", fg: "#f5f3ff", node: "#14102b", stroke: "#ff2bd6", edge: "#25f4ee", edgeOpacity: 0.35, accent: "#fffb00", font: "var(--mono, ui-monospace, monospace)", palette: ["#ff2bd6", "#25f4ee", "#fffb00", "#7cff4f", "#ff8a00", "#a78bfa", "#ff5c5c", "#f5f3ff"] },
    paper: { bg: "#fbf8f1", fg: "#1f1d1a", node: "#ffffff", stroke: "#3a352e", edge: "#5b544a", edgeOpacity: 0.6, accent: "#c2410c", font: "var(--sans, system-ui, sans-serif)", palette: PALETTE },
    mono: { bg: "#000000", fg: "#e6e6e6", node: "#000000", stroke: "#e6e6e6", edge: "#e6e6e6", edgeOpacity: 0.4, accent: "#ffffff", font: "var(--mono, ui-monospace, monospace)", palette: ["#e6e6e6", "#b3b3b3", "#808080", "#ffffff", "#cccccc", "#999999", "#666666", "#f2f2f2"] },
  };

  const clamp = (v, a, b) => Math.max(a, Math.min(b, v));
  const r2 = v => Math.round(v * 100) / 100;

  // ---------------------------------------------------------------------------------------------------- normalize
  /** Loose input -> { nodes, edges, directed, diagnostics }. Accepts { nodes, edges }, { edges } or [[a, b], ...]. */
  function normalize(input) {
    const diagnostics = [];
    const src = Array.isArray(input) ? { edges: input } : input || {};
    const directed = src.directed !== false;
    const nodes = [], byId = new Map();
    const add = (n) => {
      const o = typeof n === "object" && n ? n : { id: n };
      const id = o.id == null ? "" : String(o.id);
      if (!id) { diagnostics.push("node without an id dropped"); return; }
      if (byId.has(id)) { diagnostics.push(`duplicate node ${id} merged`); Object.assign(byId.get(id), clean(o, id)); return; }
      const c = clean(o, id);
      byId.set(id, c); nodes.push(c);
    };
    const clean = (o, id) => {
      const c = { id, label: o.label == null ? id : String(o.label) };
      if (o.group != null) c.group = String(o.group);
      if (o.color) c.color = String(o.color);
      if (o.shape) c.shape = SHAPES.includes(o.shape) ? o.shape : (diagnostics.push(`node ${id}: unknown shape ${o.shape}`), "box");
      if (o.w > 0) c.w = +o.w;
      if (o.h > 0) c.h = +o.h;
      if (o.data !== undefined) c.data = o.data;
      if (o.image) c.image = String(o.image);
      else if (o.mascot != null) {
        if (Object.hasOwn(MASCOTS, o.mascot)) c.image = MASCOTS[o.mascot];
        else diagnostics.push(`node ${id}: unknown mascot ${o.mascot}; mascots are ${Object.keys(MASCOTS).join(", ")}`);
      }
      if (o.icon) c.icon = String(o.icon);
      if (o.evidence) {
        if (typeof o.evidence === "object" && !Array.isArray(o.evidence)) c.evidence = o.evidence;
        else diagnostics.push(`node ${id}: evidence must be a CracktroDeck.evidence config object`);
      }
      return c;
    };
    for (const n of src.nodes || []) add(n);
    const edges = [];
    for (const e of src.edges || []) {
      const o = Array.isArray(e) ? { source: e[0], target: e[1], label: e[2] } : e || {};
      const s = o.source == null ? "" : String(o.source), t = o.target == null ? "" : String(o.target);
      if (!s || !t) { diagnostics.push("edge without both ends dropped"); continue; }
      for (const id of [s, t]) if (!byId.has(id)) {
        if (src.nodes && src.strict) { diagnostics.push(`edge ${s}->${t}: unknown node ${id}`); continue; }
        add({ id });
      }
      if (!byId.has(s) || !byId.has(t)) continue;
      const c = { source: s, target: t };
      if (o.label != null && o.label !== "") c.label = String(o.label);
      if (o.group != null) c.group = String(o.group);
      if (o.directed != null) c.directed = !!o.directed;
      edges.push(c);
    }
    return { nodes, edges, directed, diagnostics };
  }

  // ------------------------------------------------------------------------------------------------------ choices
  function chooseAlgorithm(g, algorithm = "auto") {
    if (algorithm !== "auto") {
      if (!ALGORITHMS.includes(algorithm)) throw new Error(`CracktroGraph: unknown algorithm ${algorithm} (${ALGORITHMS.join(", ")})`);
      return algorithm;
    }
    const big = g.nodes.length > LAYERED_MAX.nodes || g.edges.length > LAYERED_MAX.edges;
    if (big) return "mds";
    return g.directed ? "layered" : "force";
  }
  function chooseRouting(g, algorithm, routing = "auto") {
    if (routing !== "auto") {
      if (!ROUTINGS.includes(routing)) throw new Error(`CracktroGraph: unknown routing ${routing} (${ROUTINGS.join(", ")})`);
      if (routing === "sugiyama" && algorithm !== "layered") throw new Error("CracktroGraph: routing sugiyama needs algorithm layered");
      return routing;
    }
    // Spline routing costs grow with obstacles x edges; straight lines keep massive graphs interactive.
    // Layered graphs get MSAGL's Sugiyama splines: smooth curves through the layers, where the generic spline router
    // draws mostly straight shortest paths.
    if (algorithm === "layered") return g.edges.length > 2000 ? "straight" : "sugiyama";
    // Force and MDS scatter edges across each other; bundling merges them into trunks, at about 3x the spline cost
    // (around 2 s for 800 elements in the worker), so it is the default only while it stays that fast.
    const size = g.nodes.length + g.edges.length;
    return size > 1500 ? "straight" : size > BUNDLED_MAX ? "spline" : "bundled";
  }
  /** Renderer for a layout: "svg" or "webgl" (the caller still falls back to SVG when WebGL is unavailable). */
  function chooseRenderer(layout, renderer = "auto", threshold = WEBGL_THRESHOLD) {
    if (renderer === "svg" || renderer === "webgl") return renderer;
    return layout.nodes.length + layout.edges.length > threshold ? "webgl" : "svg";
  }

  /** Approximate label box when no canvas is available (Node, workers): monospace-ish 0.6em advance. */
  function estimateText(text, px = 14) { return { w: String(text).length * px * 0.6, h: px * 1.2 }; }

  // Media nodes: an avatar `image`, or an `icon` in a circle, ellipse or diamond. They are a fixed size with the label
  // drawn below, outside the boundary MSAGL clips edges to, so edges meet the circle itself. An icon in a box or round
  // node is a chip: a leading icon before the label.
  const MEDIA_SIZE = 40, ICON_PX = 16, ICON_GAP = 6, LABEL_BELOW = 22;
  /** A node's shape: its own, else circle for an image node, else the layout's default. */
  const shapeOf = (n, opts = {}) => n.shape || (n.image ? "circle" : opts.shape || "box");
  const isMedia = (n, shape) => !!n.image || (!!n.icon && shape !== "box" && shape !== "round" && shape !== "point");
  /**
   * Where a laid-out node's decorations go (offsets from its center, layout units): media (label below the node),
   * label dx, and the icon box (ix, iy, half; half 0 when the node draws no icon). An image takes precedence over an icon.
   */
  function nodeDecor(n, pad = 10) {
    const media = isMedia(n, n.shape);
    if (media) return { media, lx: 0, ix: 0, iy: 0, half: n.icon && !n.image ? Math.min(n.w, n.h) * 0.3 : 0 };
    if (!n.icon || n.shape === "point") return { media, lx: 0, ix: 0, iy: 0, half: 0 };
    const half = Math.min(ICON_PX / 2, n.h * 0.35);
    return { media, lx: (ICON_PX + ICON_GAP) / 2, ix: -n.w / 2 + pad + half, iy: 0, half };
  }

  /** Fills missing node w/h from the label size (measure: (text, px) -> { w, h }). */
  function sizeNodes(g, opts = {}) {
    const px = opts.fontSize || 14, pad = opts.padding ?? 10, measure = opts.measure || estimateText;
    for (const n of g.nodes) {
      if (n.w > 0 && n.h > 0) continue;
      const shape = shapeOf(n, opts);
      if (shape === "point") { n.w = n.w || 8; n.h = n.h || 8; continue; }
      if (isMedia(n, shape)) {
        const s = opts.mediaSize || MEDIA_SIZE, f = shape === "diamond" ? 1.4 : 1;
        n.w = n.w || r2(s * f * (shape === "ellipse" ? 1.25 : 1)); n.h = n.h || r2(s * f);
        continue;
      }
      const m = n.label ? measure(n.label, px) : { w: 0, h: px };
      let w = m.w + pad * 2 + (n.icon ? ICON_PX + ICON_GAP : 0), h = m.h + pad;
      if (shape === "circle") w = h = Math.max(w, h);
      if (shape === "ellipse") { w *= 1.25; h *= 1.3; }
      if (shape === "diamond") { w *= 1.6; h *= 1.6; }
      n.w = n.w || r2(Math.max(w, opts.minWidth || 24)); n.h = n.h || r2(Math.max(h, opts.minHeight || 20));
    }
    for (const e of g.edges) if (e.label && !(e.lw > 0)) { const m = measure(e.label, px * 0.85); e.lw = r2(m.w + 4); e.lh = r2(m.h); }
    return g;
  }

  // ---------------------------------------------------------------------------------------------- precompute keys
  // Options that change the layout; stored on every layout so a precomputed one can be checked against its source.
  const KEY_OPTIONS = ["algorithm", "routing", "direction", "nodeSep", "layerSep", "shape", "fontSize", "padding", "minWidth", "minHeight", "simplify", "mediaSize", "arrowLength", "edgePadding", "edgeSeparation"];
  function layoutOptions(opts = {}) {
    const o = {};
    for (const k of KEY_OPTIONS) if (opts[k] != null && opts[k] !== "auto") o[k] = opts[k];
    return o;
  }
  // Two FNV-1a 32-bit passes with different offsets: a 64-bit content key, not a security hash.
  function fnv(text) {
    let a = 0x811c9dc5, b = 0x050c5d1f;
    for (let i = 0; i < text.length; i++) { const c = text.charCodeAt(i); a = Math.imul(a ^ c, 0x01000193); b = Math.imul(b ^ c, 0x01000193); }
    return (a >>> 0).toString(16).padStart(8, "0") + (b >>> 0).toString(16).padStart(8, "0");
  }
  /** Content key of a graph (before label sizing) plus its layout options and the vendored MSAGL version. */
  function graphKey(input, opts = {}) {
    const g = input && input.nodes && input.diagnostics ? input : normalize(input);
    const nv = v => v === undefined ? null : v;
    return fnv(JSON.stringify([FORMAT_VERSION, MSAGL_VERSION, g.directed,
      // Media fields are appended only when present, so keys of graphs without them are unchanged.
      g.nodes.map(n => {
        const k = [n.id, n.label, nv(n.group), nv(n.color), nv(n.shape), nv(n.w), nv(n.h), nv(n.data)];
        if (n.image || n.icon || n.evidence) k.push(nv(n.image), nv(n.icon), nv(n.evidence));
        return k;
      }),
      g.edges.map(e => [e.source, e.target, nv(e.label), nv(e.group), nv(e.directed)]),
      layoutOptions(opts)]));
  }
  /** True when `layout` was not computed from `graph` (with the layout's own stored options unless `opts` is given). */
  function isStale(layoutData, graph, opts) {
    if (!layoutData || layoutData.format !== FORMAT || layoutData.version !== FORMAT_VERSION || !layoutData.key) return true;
    return layoutData.key !== graphKey(graph, opts || layoutData.options || {});
  }

  // ------------------------------------------------------------------------------------------------------- layout
  function shapeCurve(M, n, shape) {
    const c = new M.Point(0, 0), w = n.w, h = n.h;
    switch (shape) {
      case "ellipse": return M.CurveFactory.mkEllipse(w / 2, h / 2, c);
      case "circle": case "point": return M.CurveFactory.mkCircle(Math.max(w, h) / 2, c);
      case "diamond": return M.CurveFactory.mkDiamond(w / 2, h / 2, c);
      case "round": return M.CurveFactory.mkRectangleWithRoundedCorners(w, h, Math.min(h / 2, 12), Math.min(h / 2, 12), c);
      default: return M.CurveFactory.mkRectangleWithRoundedCorners(w, h, 3, 3, c);
    }
  }

  /** MSAGL curve -> SVG path data in screen space (y flipped so it grows downward). */
  function curvePath(M, curve, tolerance = 0.5) {
    const out = [];
    const pt = p => `${r2(p.x)},${r2(-p.y)}`;
    // Consecutive line points are buffered and simplified: bundled routing emits dense polylines (thousands of points per edge).
    let run = [], last = null;
    const flush = () => { for (const p of simplifyLine(run, tolerance).slice(1)) out.push(`L${pt(p)}`); run = []; };
    const lineTo = (p) => { if (!run.length) run.push(last); run.push(p); last = p; };
    const seg = (s, first) => {
      if (first && !out.length && !run.length) { out.push(`M${pt(s.start)}`); last = s.start; }
      if (s instanceof M.Curve) { for (const x of s.segs) seg(x, false); return; }
      if (s instanceof M.LineSegment) lineTo(s.end);
      else if (s instanceof M.Polyline) { for (const p of s.skip(1)) lineTo(p.point); if (s.closed) { flush(); out.push("Z"); } }
      else if (s instanceof M.BezierSeg) { flush(); out.push(`C${pt(s.B(1))} ${pt(s.B(2))} ${pt(s.B(3))}`); last = s.B(3); }
      else {
        // Ellipse arcs and anything else: sample the parametric curve.
        const a = s.parStart, b = s.parEnd, k = 16;
        for (let i = 1; i <= k; i++) lineTo(s.value(a + (b - a) * i / k));
      }
    };
    seg(curve, true);
    flush();
    return out.join("");
  }

  /** Ramer–Douglas–Peucker on {x, y} points; keeps the endpoints and every point farther than `eps` from the chord. */
  function simplifyLine(pts, eps) {
    if (pts.length < 3 || !(eps > 0)) return pts;
    const keep = new Uint8Array(pts.length); keep[0] = keep[pts.length - 1] = 1;
    const stack = [[0, pts.length - 1]], e2 = eps * eps;
    while (stack.length) {
      const [i, j] = stack.pop(), a = pts[i], b = pts[j];
      const dx = b.x - a.x, dy = b.y - a.y, len2 = dx * dx + dy * dy;
      let far = -1, best = e2;
      for (let k = i + 1; k < j; k++) {
        const p = pts[k];
        let d2;
        if (!len2) d2 = (p.x - a.x) ** 2 + (p.y - a.y) ** 2;
        else { const c = dx * (p.y - a.y) - dy * (p.x - a.x); d2 = c * c / len2; }
        if (d2 > best) { best = d2; far = k; }
      }
      if (far > 0) { keep[far] = 1; stack.push([i, far], [far, j]); }
    }
    return pts.filter((_, k) => keep[k]);
  }

  /**
   * Lays out a graph with MSAGL. `M` is the msagl namespace (window.msagl / worker global / vm export).
   * Options: algorithm (auto|layered|mds|force), routing (auto|sugiyama|spline|bundled|straight|rectilinear|none),
   * direction (TB|LR|BT|RL, layered only), nodeSep, layerSep, shape (default node shape), fontSize, padding, measure,
   * simplify (edge polyline tolerance in layout units, default 0.5; 0 keeps every routed point), arrowLength (the gap
   * MSAGL leaves between a directed edge's curve end and its target for the arrowhead, default 5), edgePadding (route
   * clearance around nodes, MSAGL default 2), edgeSeparation (gap between edges inside a bundle, bundled routing only).
   */
  function layoutSync(M, input, opts = {}) {
    if (!M || !M.layoutGeomGraph) throw new Error("CracktroGraph.layoutSync: the vendored MSAGL (engine/msagl.js) is not loaded");
    const t0 = Date.now();
    const g = input && input.nodes && input.diagnostics ? input : normalize(input);
    const key = opts.key || graphKey(g, opts);
    sizeNodes(g, opts);
    const algorithm = chooseAlgorithm(g, opts.algorithm || "auto");
    const routing = chooseRouting(g, algorithm, opts.routing || "auto");
    const graph = new M.Graph("g"), gg = new M.GeomGraph(graph);
    const gnodes = new Map();
    for (const n of g.nodes) {
      const node = graph.addNode(new M.Node(n.id)) || graph.findNode(n.id);
      const gn = new M.GeomNode(node);
      gn.boundaryCurve = shapeCurve(M, n, shapeOf(n, opts));
      gnodes.set(n.id, gn);
    }
    const gedges = [];
    for (const e of g.edges) {
      const edge = new M.Edge(gnodes.get(e.source).node, gnodes.get(e.target).node);
      const ge = new M.GeomEdge(edge);
      if (e.directed ?? g.directed) { ge.targetArrowhead = new M.Arrowhead(); if (opts.arrowLength > 0) ge.targetArrowhead.length = opts.arrowLength; }
      if (e.label) { edge.label = new M.Label(edge); ge.label = new M.GeomLabel(edge.label, new M.Size(e.lw, e.lh)); }
      gedges.push(ge);
    }
    let settings;
    if (algorithm === "layered") {
      settings = new M.SugiyamaLayoutSettings();
      const dir = String(opts.direction || "TB").toUpperCase();
      if (!(dir in DIRECTIONS)) throw new Error(`CracktroGraph: unknown direction ${opts.direction} (TB, LR, BT, RL)`);
      settings.layerDirection = DIRECTIONS[dir];
      if (opts.layerSep > 0) settings.LayerSeparation = opts.layerSep;
    } else if (algorithm === "mds") settings = new M.MdsLayoutSettings();
    else settings = new M.FastIncrementalLayoutSettings();
    if (opts.nodeSep > 0) settings.commonSettings.NodeSeparation = opts.nodeSep;
    const R = M.EdgeRoutingMode;
    const ers = settings.commonSettings.edgeRoutingSettings;
    ers.EdgeRoutingMode = ({ sugiyama: R.SugiyamaSplines, spline: R.Spline, bundled: R.SplineBundling, straight: R.StraightLine, rectilinear: R.Rectilinear, none: R.None })[routing];
    // Clearance between routes and node boundaries, and between neighbouring edges inside a bundle.
    if (opts.edgePadding > 0) ers.Padding = opts.edgePadding;
    if (opts.edgeSeparation > 0 && ers.bundlingSettings) ers.bundlingSettings.EdgeSeparation = opts.edgeSeparation;
    gg.layoutSettings = settings;
    M.layoutGeomGraph(gg, opts.cancelToken || new M.CancelToken());

    const nodes = g.nodes.map(n => {
      const c = gnodes.get(n.id).center;
      const o = { id: n.id, x: r2(c.x), y: r2(-c.y), w: n.w, h: n.h, shape: shapeOf(n, opts), label: n.label };
      if (n.group != null) o.group = n.group;
      if (n.color) o.color = n.color;
      if (n.data !== undefined) o.data = n.data;
      if (n.image) o.image = n.image;
      if (n.icon) o.icon = n.icon;
      if (n.evidence) o.evidence = n.evidence;
      return o;
    });
    const edges = g.edges.map((e, i) => {
      const ge = gedges[i], o = { source: e.source, target: e.target };
      if (ge.curve) o.d = curvePath(M, ge.curve, opts.simplify ?? 0.5);
      else { const a = nodes.find(n => n.id === e.source), b = nodes.find(n => n.id === e.target); o.d = `M${a.x},${a.y}L${b.x},${b.y}`; }
      if (ge.targetArrowhead && ge.curve) { const b = ge.curve.end, t = ge.targetArrowhead.tipPosition; if (t) o.arrow = [r2(b.x), r2(-b.y), r2(t.x), r2(-t.y)]; }
      if (e.label) { o.label = e.label; if (ge.label) o.lx = r2(ge.label.center.x), o.ly = r2(-ge.label.center.y); }
      if (e.group != null) o.group = e.group;
      return o;
    });
    const bb = bounds(nodes, edges);
    const unrouted = routing === "none" ? 0 : gedges.filter(ge => !ge.curve).length;
    const diagnostics = unrouted ? [...g.diagnostics, `${unrouted} of ${gedges.length} edges were not routed and are drawn as straight center lines (${routing} routing failed${routing === "bundled" ? "; keep edgePadding below nodeSep / 2, see microsoft/msagljs#179" : ""})`] : g.diagnostics;
    return {
      format: FORMAT, version: FORMAT_VERSION, key, options: layoutOptions(opts),
      engine: { name: "msagl", version: MSAGL_VERSION, algorithm, routing, ms: Date.now() - t0 },
      directed: g.directed, bbox: bb, nodes, edges, diagnostics,
    };
  }

  function bounds(nodes, edges) {
    let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
    for (const n of nodes) {
      // A media node's label hangs below it (nodeDecor), so fitted views keep it on screen.
      const below = n.label && isMedia(n, n.shape) ? LABEL_BELOW : 0;
      x0 = Math.min(x0, n.x - n.w / 2); y0 = Math.min(y0, n.y - n.h / 2); x1 = Math.max(x1, n.x + n.w / 2); y1 = Math.max(y1, n.y + n.h / 2 + below);
    }
    for (const e of edges || []) for (const [x, y] of pathPoints(e.d, 2)) { x0 = Math.min(x0, x); y0 = Math.min(y0, y); x1 = Math.max(x1, x); y1 = Math.max(y1, y); }
    if (!isFinite(x0)) return { x: 0, y: 0, w: 0, h: 0 };
    return { x: r2(x0), y: r2(y0), w: r2(x1 - x0), h: r2(y1 - y0) };
  }

  /** Flattens our path subset (M, L, C, Z) into a polyline; `steps` segments per cubic. */
  function pathPoints(d, steps = 8) {
    const pts = [], re = /([MLCZ])([^MLCZ]*)/g;
    let m, cur = [0, 0], start = [0, 0];
    while ((m = re.exec(d || ""))) {
      const v = m[2].trim() ? m[2].trim().split(/[\s,]+/).map(Number) : [];
      if (m[1] === "M") { cur = [v[0], v[1]]; start = cur; pts.push(cur); }
      else if (m[1] === "L") { cur = [v[0], v[1]]; pts.push(cur); }
      else if (m[1] === "Z") { cur = start; pts.push(cur); }
      else {
        const [x0, y0] = cur;
        for (let i = 1; i <= steps; i++) {
          const t = i / steps, u = 1 - t;
          pts.push([u * u * u * x0 + 3 * u * u * t * v[0] + 3 * u * t * t * v[2] + t * t * t * v[4], u * u * u * y0 + 3 * u * u * t * v[1] + 3 * u * t * t * v[3] + t * t * t * v[5]]);
        }
        cur = [v[4], v[5]];
      }
    }
    return pts;
  }

  /** Throws unless `l` is a cracktro-graph-layout v1 object. */
  function validateLayout(l) {
    if (!l || l.format !== FORMAT) throw new Error(`CracktroGraph: not a ${FORMAT} object`);
    if (l.version !== FORMAT_VERSION) throw new Error(`CracktroGraph: unsupported layout version ${l.version}`);
    if (!Array.isArray(l.nodes) || !Array.isArray(l.edges)) throw new Error("CracktroGraph: layout needs nodes and edges arrays");
    return l;
  }

  // ------------------------------------------------------------------------------------------------------------- tours
  // A tour is an ordered list of stops through a laid-out graph. tourSync compiles a spec against a layout into a
  // serializable cracktro-graph-tour (resolved node ids, path edges, framing boxes and a camera route sampled at equal
  // arc length along the routed edge curves), so the viewer only plays it back. With MSAGL (worker, Node) the curves are
  // rebuilt as native MSAGL Curves (length, getParameterAtLength, value, reverse) and `rank` stops use MSAGL's pageRank;
  // without it (M = null) the same geometry comes from flattened polylines and rank falls back to degree.
  const TOUR_FORMAT = "cracktro-graph-tour";
  const TOUR_VERSION = 1;
  const STOP_KEYS = ["node", "nodes", "group", "rank", "path", "neighbors", "caption", "zoom", "padding", "overview", "view", "select"];

  /** Content key of a tour spec against a layout (its key), so a precomputed tour can be checked. */
  function tourKey(layoutData, spec) {
    return fnv(JSON.stringify([TOUR_VERSION, MSAGL_VERSION, layoutData?.key || null, normalizeTourSpec(spec)]));
  }
  /** True when `tour` was not compiled for `layout` (and, when given, from `spec`). */
  function isTourStale(tourData, layoutData, spec) {
    if (!tourData || tourData.format !== TOUR_FORMAT || tourData.version !== TOUR_VERSION) return true;
    if (tourData.layout !== (layoutData?.key || null)) return true;
    return spec ? tourData.key !== tourKey(layoutData, spec) : false;
  }
  /** An array of stops or { stops, start, directed } -> { stops, start?, directed } with only the known stop keys. */
  function normalizeTourSpec(spec) {
    const s = Array.isArray(spec) ? { stops: spec } : spec || {};
    if (!Array.isArray(s.stops) || !s.stops.length) throw new Error("CracktroGraph.tour: a tour needs a non-empty stops array");
    const pick = (st, what) => {
      if (st == null || typeof st !== "object" || Array.isArray(st)) throw new Error(`CracktroGraph.tour: ${what} must be an object`);
      const o = {};
      for (const k of STOP_KEYS) if (st[k] !== undefined) o[k] = st[k];
      return o;
    };
    const out = { stops: s.stops.map((st, i) => pick(st, `stop ${i + 1}`)), directed: !!s.directed };
    if (s.start != null) out.start = pick(s.start, "start");
    return out;
  }

  // Edge geometry: an MSAGL Curve (native arc length and sampling) or a flattened polyline with the same interface.
  function edgeCurve(M, d) {
    if (M && M.Curve) {
      const c = new M.Curve(), re = /([MLCZ])([^MLCZ]*)/g;
      let m, cur = null, start = null;
      while ((m = re.exec(d || ""))) {
        const v = m[2].trim() ? m[2].trim().split(/[\s,]+/).map(Number) : [];
        if (m[1] === "M") { cur = start = new M.Point(v[0], v[1]); continue; }
        const to = m[1] === "Z" ? start : m[1] === "L" ? new M.Point(v[0], v[1]) : new M.Point(v[4], v[5]);
        if (m[1] === "C") c.addSegment(new M.BezierSeg(cur, new M.Point(v[0], v[1]), new M.Point(v[2], v[3]), to));
        else if (to.x !== cur.x || to.y !== cur.y) c.addSegment(M.LineSegment.mkPP(cur, to));
        cur = to;
      }
      return c.segs.length ? c : null;
    }
    const pts = pathPoints(d, 8);
    return pts.length > 1 ? pts : null;
  }
  const curveLength = (M, c) => !c ? 0 : M && M.Curve ? c.length : c.reduce((s, p, i) => i ? s + Math.hypot(p[0] - c[i - 1][0], p[1] - c[i - 1][1]) : 0, 0);

  /** Joins oriented edge curves (bridging the gaps through nodes) and samples `n + 1` points at equal arc length. */
  function sampleRoute(M, parts, n) {
    if (M && M.Curve) {
      const all = new M.Curve();
      for (const p of parts) {
        const c = p.reverse ? p.curve.reverse() : p.curve;
        if (all.segs.length) { const e = all.end, s = c.start; if (Math.hypot(e.x - s.x, e.y - s.y) > 1e-6) all.addSegment(M.LineSegment.mkPP(e, s)); }
        for (const s of c.segs) all.addSegment(s);
      }
      const total = all.length, out = [];
      for (let i = 0; i <= n; i++) { const p = all.value(all.getParameterAtLength(total * i / n)); out.push([r2(p.x), r2(p.y)]); }
      return { total, points: out };
    }
    const pts = [];
    for (const p of parts) for (const q of p.reverse ? [...p.curve].reverse() : p.curve) pts.push(q);
    const cum = [0];
    for (let i = 1; i < pts.length; i++) cum.push(cum[i - 1] + Math.hypot(pts[i][0] - pts[i - 1][0], pts[i][1] - pts[i - 1][1]));
    const total = cum[cum.length - 1], out = [];
    for (let i = 0, j = 1; i <= n; i++) {
      const at = total * i / n;
      while (j < pts.length - 1 && cum[j] < at) j++;
      const a = pts[j - 1], b = pts[j], f = cum[j] > cum[j - 1] ? (at - cum[j - 1]) / (cum[j] - cum[j - 1]) : 0;
      out.push([r2(a[0] + (b[0] - a[0]) * f), r2(a[1] + (b[1] - a[1]) * f)]);
    }
    return { total, points: out };
  }

  /** Dijkstra over the drawn edge lengths, from node index `a` to `b`; returns [nodes, edges] or null. */
  function shortestPath(adjacency, weight, count, a, b) {
    const dist = new Float64Array(count).fill(Infinity), via = new Int32Array(count).fill(-1), done = new Uint8Array(count);
    const heap = [[0, a]];
    const push = (x) => { heap.push(x); let i = heap.length - 1; while (i) { const p = (i - 1) >> 1; if (heap[p][0] <= heap[i][0]) break; [heap[p], heap[i]] = [heap[i], heap[p]]; i = p; } };
    const pop = () => {
      const top = heap[0], last = heap.pop();
      if (heap.length) { heap[0] = last; let i = 0; for (;;) { const l = 2 * i + 1, r = l + 1; let m = i; if (l < heap.length && heap[l][0] < heap[m][0]) m = l; if (r < heap.length && heap[r][0] < heap[m][0]) m = r; if (m === i) break; [heap[m], heap[i]] = [heap[i], heap[m]]; i = m; } }
      return top;
    };
    dist[a] = 0;
    while (heap.length) {
      const [d, u] = pop();
      if (done[u]) continue;
      done[u] = 1;
      if (u === b) break;
      for (const [v, ei] of adjacency[u]) { const nd = d + weight[ei]; if (nd < dist[v]) { dist[v] = nd; via[v] = ei; push([nd, v]); } }
    }
    if (!done[b]) return null;
    const nodes = [b], edges = [];
    for (let u = b; u !== a;) { const ei = via[u]; edges.push(ei); u = adjacency.other(ei, u); nodes.push(u); }
    return [nodes.reverse(), edges.reverse()];
  }

  /**
   * Compiles a tour spec against a layout. `M` is the msagl namespace or null. spec: an array of stops or
   * { stops, directed }; each stop is an object with any of: node, nodes (ids), group, rank (top-k nodes by MSAGL's
   * pageRank, which spreads rank over edges in both directions, so it is undirected centrality), path (ids; the shortest drawn route through them, following edge direction when directed), neighbors,
   * caption, zoom (max zoom), padding (px), view ({ x, y, w, h } in layout units: the camera shows exactly this box, edge to
   * edge, instead of fitting the stop's nodes, e.g. a zoomed-in opening view), select (ids: the stop's selected nodes,
   * marked over the lit ones; without it nothing is selected); an empty stop (or overview: true) frames the whole graph.
   * spec.start, a stop with the same keys, is the state the tour opens in before its first stop (default: the whole
   * graph, nothing lit or selected), e.g. { view, select, caption }.
   */
  function tourSync(M, layoutData, spec) {
    const L = validateLayout(layoutData), s = normalizeTourSpec(spec);
    const nodes = L.nodes, index = new Map(nodes.map((n, i) => [n.id, i]));
    const live = [];
    L.edges.forEach((e, i) => { const a = index.get(e.source), b = index.get(e.target); if (a != null && b != null) live.push([i, a, b]); });
    const curves = new Map(), curveOf = (i) => { if (!curves.has(i)) curves.set(i, edgeCurve(M, L.edges[i].d)); return curves.get(i); };
    const weight = new Float64Array(L.edges.length);
    let adjacency = null, ranking = null;
    const ends = (ei) => [index.get(L.edges[ei].source), index.get(L.edges[ei].target)];
    const graphAdj = () => {
      if (adjacency) return adjacency;
      adjacency = nodes.map(() => []);
      for (const [i, a, b] of live) {
        // Drawn length, so the route the camera follows is the shortest one on screen; a hair of cost per hop breaks ties.
        weight[i] = curveLength(M, curveOf(i)) + 1e-3;
        adjacency[a].push([b, i]);
        if (!s.directed) adjacency[b].push([a, i]);
      }
      adjacency.other = (ei, u) => { const [a, b] = ends(ei); return u === b ? a : b; };
      return adjacency;
    };
    const rank = () => {
      if (ranking) return ranking;
      let score;
      if (M && M.pageRank && M.Graph) {
        const g = new M.Graph("tour"), gn = nodes.map(n => g.addNode(new M.Node(n.id)) || g.findNode(n.id));
        for (const [, a, b] of live) new M.Edge(gn[a], gn[b]);
        const pr = M.pageRank(g, 0.85);
        score = gn.map(n => pr.get(n) || 0);
      } else {
        score = nodes.map(() => 0);
        for (const [, a, b] of live) { score[a]++; score[b]++; }
      }
      return ranking = nodes.map((_, i) => i).sort((a, b) => score[b] - score[a] || a - b);
    };
    const where = (k) => k < 0 ? "start" : `stop ${k + 1}`;
    const idx = (id, k) => {
      const i = index.get(String(id));
      if (i == null) throw new Error(`CracktroGraph.tour: ${where(k)} names unknown node ${id}`);
      return i;
    };

    const compile = (st, k) => {
      const set = new Set(), out = { kind: "overview" };
      for (const id of [].concat(st.node ?? [], st.nodes ?? [])) set.add(idx(id, k));
      for (const g of [].concat(st.group ?? [])) {
        let hit = 0;
        nodes.forEach((n, i) => { if (n.group != null && String(n.group) === String(g)) { set.add(i); hit++; } });
        if (!hit) throw new Error(`CracktroGraph.tour: ${where(k)} names unknown group ${g}`);
      }
      if (st.rank > 0) for (const i of rank().slice(0, st.rank)) set.add(i);
      if (st.neighbors) {
        const adj = nodes.map(() => []);
        for (const [, a, b] of live) { adj[a].push(b); adj[b].push(a); }
        for (const i of [...set]) for (const j of adj[i]) set.add(j);
      }
      if (set.size) out.kind = "nodes";
      if (st.path) {
        const way = [].concat(st.path).map(id => idx(id, k));
        if (way.length < 2) throw new Error(`CracktroGraph.tour: ${where(k)} path needs at least two nodes`);
        const adjacency = graphAdj(), pathNodes = [way[0]], pathEdges = [];
        for (let w = 1; w < way.length; w++) {
          const leg = shortestPath(adjacency, weight, nodes.length, way[w - 1], way[w]);
          if (!leg) throw new Error(`CracktroGraph.tour: ${where(k)} has no ${s.directed ? "directed " : ""}path from ${nodes[way[w - 1]].id} to ${nodes[way[w]].id}`);
          pathNodes.push(...leg[0].slice(1)); pathEdges.push(...leg[1]);
        }
        for (const i of pathNodes) set.add(i);
        out.kind = "path";
        out.path = pathNodes.map(i => nodes[i].id);
        out.edges = pathEdges;
        const parts = [], lens = [];
        pathEdges.forEach((ei, j) => {
          const c = curveOf(ei);
          if (!c) { lens.push(0); return; }
          parts.push({ curve: c, reverse: ends(ei)[0] !== pathNodes[j] });
          lens.push(curveLength(M, c));
        });
        if (parts.length) {
          const steps = clamp(Math.ceil(lens.reduce((a, b) => a + b, 0) / 24), 8, 96);
          const r = sampleRoute(M, parts, steps), sum = lens.reduce((a, b) => a + b, 0) || 1;
          out.route = r.points;
          out.length = r2(r.total);
          // Arc fraction at which the camera reaches each path node, so playback can light them in order.
          let acc = 0;
          out.marks = [0, ...lens.map(l => Math.round((acc += l) / sum * 1e4) / 1e4)];
        }
      }
      const ids = [...set];
      if (ids.length) {
        let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
        for (const i of ids) { const n = nodes[i]; x0 = Math.min(x0, n.x - n.w / 2); y0 = Math.min(y0, n.y - n.h / 2); x1 = Math.max(x1, n.x + n.w / 2); y1 = Math.max(y1, n.y + n.h / 2); }
        for (const [x, y] of out.route || []) { x0 = Math.min(x0, x); y0 = Math.min(y0, y); x1 = Math.max(x1, x); y1 = Math.max(y1, y); }
        out.frame = { x: r2(x0), y: r2(y0), w: r2(x1 - x0), h: r2(y1 - y0) };
      } else out.frame = { ...(L.bbox || bounds(nodes, L.edges)) };
      out.nodes = ids.sort((a, b) => a - b).map(i => nodes[i].id);
      if (st.caption) out.caption = String(st.caption);
      if (st.zoom > 0) out.zoom = st.zoom;
      if (st.padding >= 0) out.padding = st.padding;
      if (st.view != null) {
        const v = st.view, ok = v && typeof v === "object" && ["x", "y", "w", "h"].every(k => Number.isFinite(v[k])) && v.w > 0 && v.h > 0;
        if (!ok) throw new Error(`CracktroGraph.tour: ${where(k)} view must be { x, y, w, h } with a positive width and height`);
        out.view = { x: r2(v.x), y: r2(v.y), w: r2(v.w), h: r2(v.h) };
      }
      if (st.select != null) out.select = [...new Set([].concat(st.select).map(id => idx(id, k)))].map(i => nodes[i].id);
      return out;
    };
    const stops = s.stops.map(compile);
    const start = s.start ? compile(s.start, -1) : null;
    return {
      format: TOUR_FORMAT, version: TOUR_VERSION, key: tourKey(L, s), layout: L.key || null, spec: s,
      engine: { name: M && M.Curve ? "msagl" : "js", version: MSAGL_VERSION, rank: M && M.pageRank ? "pageRank" : "degree" },
      stops, ...(start ? { start } : {}),
    };
  }

  /** Throws unless `t` is a cracktro-graph-tour v1 object. */
  function validateTour(t) {
    if (!t || t.format !== TOUR_FORMAT) throw new Error(`CracktroGraph: not a ${TOUR_FORMAT} object`);
    if (t.version !== TOUR_VERSION) throw new Error(`CracktroGraph: unsupported tour version ${t.version}`);
    if (!Array.isArray(t.stops) || !t.stops.length) throw new Error("CracktroGraph: a tour needs stops");
    return t;
  }

  // ------------------------------------------------------------------------------------------ packed (.cgl) layouts
  // The same layout in a compact binary container that decodes straight into typed edge geometry (graph.md):
  //   bytes 0-3 "CGLB", byte 4 container version, bytes 5-7 zero, bytes 8-11 meta length (u32 LE), the meta JSON
  //   (UTF-8: every non-numeric field, the key and options, strings and section lengths), then four sections of
  //   LEB128 varints: node columns, edge columns, path ops (M L C Z, one byte each) and path coordinates (zigzag deltas).
  // Coordinates are integers in 1/scale layout units; scale 100 is the 0.01 precision layoutSync rounds to, so the
  // default round trip is lossless.
  const PACKED_MAGIC = [0x43, 0x47, 0x4c, 0x42];
  const PACKED_VERSION = 1;
  const PATH_OPS = "MLCZ", OP_ARGS = [2, 2, 6, 0];
  const NODE_KEYS = ["id", "x", "y", "w", "h", "shape", "label", "group"], EDGE_KEYS = ["source", "target", "d", "arrow"];

  const asBytes = (b) => b instanceof Uint8Array ? b : b instanceof ArrayBuffer ? new Uint8Array(b) : ArrayBuffer.isView(b) ? new Uint8Array(b.buffer, b.byteOffset, b.byteLength) : null;
  /** True when `data` (ArrayBuffer or byte view) starts with the packed layout magic. */
  function isPacked(data) {
    const b = asBytes(data);
    return !!b && b.length >= 12 && PACKED_MAGIC.every((m, i) => b[i] === m);
  }

  function varintWriter() {
    let a = new Uint8Array(4096), n = 0;
    const w = {
      u(v) {
        if (n + 10 > a.length) { const b = new Uint8Array(a.length * 2); b.set(a); a = b; }
        while (v >= 128) { a[n++] = (v % 128) | 128; v = Math.floor(v / 128); }
        a[n++] = v;
      },
      s(v) { w.u(v < 0 ? -2 * v - 1 : 2 * v); },
      bytes: () => a.subarray(0, n),
    };
    return w;
  }

  /** Splits our path subset (M, L, C, Z with absolute coordinates) into op codes and numbers, or throws. */
  function pathOps(d, at) {
    const ops = [], nums = [], re = /([A-DF-Za-df-z])([^A-DF-Za-df-z]*)/g;
    let m;
    while ((m = re.exec(d || ""))) {
      const op = PATH_OPS.indexOf(m[1]), v = m[2].trim() ? m[2].trim().split(/[\s,]+/).map(Number) : [];
      if (op < 0) throw new Error(`CracktroGraph.encodeLayout: ${at}: unsupported path command ${m[1]} (only M, L, C and Z)`);
      if (v.length !== OP_ARGS[op] || !v.every(isFinite)) throw new Error(`CracktroGraph.encodeLayout: ${at}: malformed ${m[1]} segment`);
      ops.push(op); for (const x of v) nums.push(x);
    }
    return { ops, nums };
  }

  /**
   * Layout -> packed bytes (Uint8Array). opts.precision (layout units, default 0.01) quantizes coordinates and sizes;
   * coarser precision gives smaller files. Edge paths must use absolute M, L, C and Z commands (layoutSync output does).
   */
  function encodeLayout(l, opts = {}) {
    validateLayout(l);
    const precision = opts.precision ?? 0.01, scale = Math.round(1 / precision);
    if (!(scale >= 1) || !isFinite(scale)) throw new Error("CracktroGraph.encodeLayout: precision must be a positive number no larger than 1");
    const q = (v) => Math.round(v * scale);
    const index = new Map(l.nodes.map((n, i) => [n.id, i]));
    const groups = [], shapes = [], gi = new Map(), si = new Map();
    const slot = (v, list, m) => { if (v == null) return 0; if (!m.has(v)) { m.set(v, list.length); list.push(v); } return m.get(v) + 1; };
    const extra = (o, keys) => { let x = null; for (const k of Object.keys(o)) if (!keys.includes(k) && o[k] !== undefined) (x ||= {})[k] = o[k]; return x; };
    const N = varintWriter(), nodeExtra = {};
    let p = 0;
    for (const n of l.nodes) { N.s(q(n.x) - p); p = q(n.x); }
    p = 0;
    for (const n of l.nodes) { N.s(q(n.y) - p); p = q(n.y); }
    for (const n of l.nodes) N.s(q(n.w));
    for (const n of l.nodes) N.s(q(n.h));
    for (const n of l.nodes) N.u(slot(n.shape, shapes, si));
    for (const n of l.nodes) N.u(slot(n.group, groups, gi));
    l.nodes.forEach((n, i) => { const x = extra(n, NODE_KEYS); if (x) nodeExtra[i] = x; });
    const E = varintWriter(), ops = [], C = varintWriter(), edgeExtra = {};
    const px = [0, 0];
    const coord = (v, axis) => { const k = q(v); C.s(k - px[axis]); px[axis] = k; };
    const paths = l.edges.map((e, i) => {
      for (const end of ["source", "target"]) if (!index.has(e[end])) throw new Error(`CracktroGraph.encodeLayout: edge ${i}: unknown ${end} ${e[end]}`);
      return pathOps(e.d, `edge ${i}`);
    });
    for (const e of l.edges) E.u(index.get(e.source));
    for (const e of l.edges) E.u(index.get(e.target));
    for (const e of l.edges) E.u(e.arrow ? 1 : 0);
    paths.forEach(pp => E.u(pp.ops.length));
    l.edges.forEach((e, i) => {
      const pp = paths[i];
      for (const op of pp.ops) ops.push(op);
      pp.nums.forEach((v, k) => coord(v, k & 1));
      if (e.arrow) e.arrow.forEach((v, k) => coord(v, k & 1));
      const x = extra(e, EDGE_KEYS); if (x) edgeExtra[i] = x;
    });
    const sections = [N.bytes(), E.bytes(), Uint8Array.from(ops), C.bytes()];
    const top = {};
    for (const k of Object.keys(l)) if (k !== "paths") top[k] = k === "nodes" || k === "edges" ? null : l[k];
    const meta = { layout: top, scale, nodes: l.nodes.length, edges: l.edges.length, ids: l.nodes.map(n => n.id),
      labels: l.nodes.map(n => n.label === n.id ? 0 : n.label ?? null), groups, shapes, nodeExtra, edgeExtra, sections: sections.map(s => s.length) };
    const head = new TextEncoder().encode(JSON.stringify(meta));
    const out = new Uint8Array(12 + head.length + sections.reduce((a, s) => a + s.length, 0));
    out.set(PACKED_MAGIC); out[4] = PACKED_VERSION;
    new DataView(out.buffer).setUint32(8, head.length, true);
    out.set(head, 12);
    let at = 12 + head.length;
    for (const s of sections) { out.set(s, at); at += s.length; }
    return out;
  }

  /** Packed edge path -> SVG path data, using the same number formatting as layoutSync. */
  function packedPath(P, i) {
    const C = P.coords;
    let s = "", c = P.coordStart[i];
    for (let k = P.opStart[i]; k < P.opStart[i + 1]; k++) {
      const op = P.ops[k];
      if (op === 3) s += "Z";
      else if (op === 2) { s += `C${C[c]},${C[c + 1]} ${C[c + 2]},${C[c + 3]} ${C[c + 4]},${C[c + 5]}`; c += 6; }
      else { s += `${op ? "L" : "M"}${C[c]},${C[c + 1]}`; c += 2; }
    }
    return s;
  }

  function unpack(data) {
    const b = asBytes(data), fail = (m) => { throw new Error(`CracktroGraph: packed layout: ${m}`); };
    if (!isPacked(b)) fail("bad magic");
    if (b[4] !== PACKED_VERSION) fail(`unsupported container version ${b[4]} (this graph.js reads ${PACKED_VERSION})`);
    const len = new DataView(b.buffer, b.byteOffset, b.byteLength).getUint32(8, true);
    if (12 + len > b.length) fail("truncated header");
    const meta = JSON.parse(new TextDecoder().decode(b.subarray(12, 12 + len)));
    const scale = meta.scale, N = meta.nodes, E = meta.edges;
    let pos = 12 + len, end = pos;
    const section = (k) => { pos = end; end = pos + meta.sections[k]; if (end > b.length) fail("truncated section"); };
    const u = () => {
      let v = 0, mul = 1, c;
      do { if (pos >= end) fail("truncated varint"); c = b[pos++]; v += (c & 127) * mul; mul *= 128; } while (c & 128);
      return v;
    };
    const s = () => { const v = u(); return v % 2 ? -(v + 1) / 2 : v / 2; };
    section(0);
    const col = (delta) => { const a = new Float64Array(N); let p = 0; for (let i = 0; i < N; i++) { p = delta ? p + s() : s(); a[i] = p / scale; } return a; };
    const xs = col(true), ys = col(true), ws = col(false), hs = col(false);
    const sh = new Uint32Array(N), gr = new Uint32Array(N);
    for (let i = 0; i < N; i++) sh[i] = u();
    for (let i = 0; i < N; i++) gr[i] = u();
    const nodes = new Array(N);
    for (let i = 0; i < N; i++) {
      const id = meta.ids[i], lb = meta.labels[i];
      const n = { id, x: xs[i], y: ys[i], w: ws[i], h: hs[i] };
      if (sh[i]) n.shape = meta.shapes[sh[i] - 1];
      n.label = lb === 0 || lb === null ? id : lb;
      if (gr[i]) n.group = meta.groups[gr[i] - 1];
      const x = meta.nodeExtra?.[i]; if (x) Object.assign(n, x);
      nodes[i] = n;
    }
    section(1);
    const src = new Uint32Array(E), tgt = new Uint32Array(E), fl = new Uint8Array(E), opStart = new Uint32Array(E + 1);
    for (let i = 0; i < E; i++) src[i] = u();
    for (let i = 0; i < E; i++) tgt[i] = u();
    for (let i = 0; i < E; i++) fl[i] = u();
    for (let i = 0; i < E; i++) opStart[i + 1] = opStart[i] + u();
    section(2);
    if (meta.sections[2] !== opStart[E]) fail("op count mismatch");
    const ops = b.slice(pos, end), coordStart = new Uint32Array(E + 1);
    let total = 0;
    for (let i = 0; i < E; i++) { for (let k = opStart[i]; k < opStart[i + 1]; k++) total += OP_ARGS[ops[k]] ?? fail(`bad op ${ops[k]}`); coordStart[i + 1] = total; }
    section(3);
    const coords = new Float64Array(total), px = [0, 0];
    const P = { ops, opStart, coords, coordStart, dirty: false };
    const edges = new Array(E);
    for (let i = 0; i < E; i++) {
      for (let k = coordStart[i]; k < coordStart[i + 1]; k++) { const a = k & 1; px[a] += s(); coords[k] = px[a] / scale; }
      const e = { source: meta.ids[src[i]], target: meta.ids[tgt[i]] };
      // d is built on first read (the SVG renderer, JSON.stringify); WebGL draws from P without it. Assigning d,
      // before or after a read, replaces it and marks the packed geometry stale.
      let d = null;
      Object.defineProperty(e, "d", {
        enumerable: true, configurable: true,
        get() { return d ??= packedPath(P, i); },
        set(v) { P.dirty = true; Object.defineProperty(e, "d", { value: v, writable: true, enumerable: true, configurable: true }); },
      });
      if (fl[i] & 1) { const a = []; for (let k = 0; k < 4; k++) { px[k & 1] += s(); a.push(px[k & 1] / scale); } e.arrow = a; }
      const x = meta.edgeExtra?.[i]; if (x) Object.assign(e, x);
      edges[i] = e;
    }
    const out = meta.layout;
    out.nodes = nodes; out.edges = edges;
    Object.defineProperty(out, "paths", { value: P, enumerable: false, configurable: true });
    return validateLayout(out);
  }

  /**
   * Bytes or text of a layout file -> its value: a packed layout is decoded (auto-detected by its magic), anything
   * else is parsed as JSON (a JSON layout, or a graph for layout()). Objects pass through unchanged.
   */
  function decodeLayout(data) {
    if (typeof data === "string") return JSON.parse(data);
    if (isPacked(data)) return unpack(data);
    const b = asBytes(data);
    return b ? JSON.parse(new TextDecoder().decode(b)) : data;
  }

  /**
   * Edge geometry for the WebGL renderer as typed arrays: `line` holds two vertices (x, y) per segment with the owning
   * edge in `lineEdge`, `tri` three vertices per arrowhead with `triEdge`. Cubics are flattened into `steps` segments.
   * Packed layouts are read from their typed paths; JSON ones are parsed from each edge's path data.
   */
  function edgeGeometry(L, steps = 8) {
    const edges = L.edges, P = L.paths && !L.paths.dirty ? L.paths : null;
    const flat = P ? null : edges.map(e => pathPoints(e.d, steps));
    let segs = 0, arrows = 0;
    for (let i = 0; i < edges.length; i++) {
      let n = 0;
      if (P) for (let k = P.opStart[i]; k < P.opStart[i + 1]; k++) n += P.ops[k] === 2 ? steps : 1;
      else n = flat[i].length;
      if (n > 1) segs += n - 1;
      if (edges[i].arrow) arrows++;
    }
    const line = new Float32Array(segs * 4), lineEdge = new Uint32Array(segs * 2), tri = new Float32Array(arrows * 6), triEdge = new Uint32Array(arrows * 3);
    let v = 0, a = 0, px = 0, py = 0, has = false, ei = 0;
    const emit = (x, y) => {
      if (has) { const o = v * 2; line[o] = px; line[o + 1] = py; line[o + 2] = x; line[o + 3] = y; lineEdge[v] = lineEdge[v + 1] = ei; v += 2; }
      px = x; py = y; has = true;
    };
    for (ei = 0; ei < edges.length; ei++) {
      has = false; px = py = 0;
      if (P) {
        const C = P.coords;
        let c = P.coordStart[ei], sx = 0, sy = 0;
        for (let k = P.opStart[ei]; k < P.opStart[ei + 1]; k++) {
          const op = P.ops[k];
          if (op === 3) emit(sx, sy);
          else if (op === 2) {
            const x0 = px, y0 = py;
            for (let j = 1; j <= steps; j++) {
              const t = j / steps, u = 1 - t;
              emit(u * u * u * x0 + 3 * u * u * t * C[c] + 3 * u * t * t * C[c + 2] + t * t * t * C[c + 4], u * u * u * y0 + 3 * u * u * t * C[c + 1] + 3 * u * t * t * C[c + 3] + t * t * t * C[c + 5]);
            }
            c += 6;
          } else { if (op === 0) { sx = C[c]; sy = C[c + 1]; } emit(C[c], C[c + 1]); c += 2; }
        }
      } else for (const p of flat[ei]) emit(p[0], p[1]);
      if (edges[ei].arrow) for (const [x, y] of arrowPoints(edges[ei].arrow)) { tri[a * 2] = x; tri[a * 2 + 1] = y; triEdge[a++] = ei; }
    }
    return { line, lineEdge, tri, triEdge };
  }

  // ------------------------------------------------------------------------------------------- async (worker) layout
  const scriptUrl = (name) => new URL(name, SELF_URL || root.location?.href || "about:blank").href;

  /** Canvas text measure for the page (labels sized with the real font before the worker lays out). */
  function canvasMeasure(font) {
    const c = root.document?.createElement("canvas")?.getContext?.("2d");
    if (!c) return estimateText;
    return (text, px) => { c.font = `${px}px ${font || "ui-monospace, monospace"}`; const m = c.measureText(text); return { w: m.width, h: px * 1.2 }; };
  }

  /** Source of the dedicated worker: loads the vendored MSAGL and this file, then answers one layout or tour request. */
  function workerSource(msaglUrl, graphUrl) {
    return `try{importScripts(${JSON.stringify(msaglUrl)},${JSON.stringify(graphUrl)});}catch(e){postMessage({boot:String(e&&e.message||e)});}
onmessage=function(e){try{var d=e.data;postMessage({ok:d.op==="tour"?self.CracktroGraph.tourSync(self.msagl,d.l,d.s):self.CracktroGraph.layoutSync(self.msagl,d.g,d.o)});}catch(err){postMessage({error:String(err&&err.message||err)});}};`;
  }

  /**
   * Async layout in a dedicated Web Worker (one per call, terminated when it answers): the page never runs MSAGL, so
   * a massive layout cannot freeze the deck. opts.signal (AbortSignal) terminates the worker; opts.font sizes labels
   * with a canvas before the graph is posted. Rejects (it never falls back to the main thread) when Workers are
   * unavailable or cannot load engine/msagl.js; precompute with graph/layout.mjs for those hosts.
   */
  function layout(input, opts = {}) {
    const { signal, measure, font, onStale, ...rest } = opts;
    if (typeof root.Worker !== "function" || !root.Blob || !root.URL?.createObjectURL)
      return Promise.reject(new Error("CracktroGraph.layout: Web Workers are unavailable; graph layout never runs on the main thread (precompute it with graph/layout.mjs)"));
    const g = normalize(input);
    rest.key = graphKey(g, rest);
    sizeNodes(g, { ...rest, measure: measure || canvasMeasure(font) });
    return runWorker({ g, o: rest }, signal, "layout");
  }

  /** Posts one message to a fresh worker (terminated when it answers or on abort) and resolves with its answer. */
  function runWorker(message, signal, what) {
    const name = `CracktroGraph.${what}`;
    if (typeof root.Worker !== "function" || !root.Blob || !root.URL?.createObjectURL)
      return Promise.reject(new Error(`${name}: Web Workers are unavailable; MSAGL never runs on the main thread (precompute with graph/layout.mjs)`));
    return new Promise((resolve, reject) => {
      if (signal?.aborted) return reject(abortError());
      const url = root.URL.createObjectURL(new root.Blob([workerSource(scriptUrl("msagl.js"), scriptUrl("graph.js"))], { type: "text/javascript" }));
      let w;
      try { w = new root.Worker(url, { name: "cracktro-graph" }); }
      catch (err) { root.URL.revokeObjectURL(url); return reject(new Error(`${name}: cannot start the worker: ${err.message}`)); }
      const done = () => { w.terminate(); root.URL.revokeObjectURL(url); signal?.removeEventListener?.("abort", abort); };
      const abort = () => { done(); reject(abortError()); };
      signal?.addEventListener?.("abort", abort);
      w.onerror = (e) => { e.preventDefault?.(); done(); reject(new Error(`${name}: worker failed: ${e.message || "unknown error"}`)); };
      w.onmessage = (e) => {
        const d = e.data || {};
        done();
        if (d.boot) { const err = new Error(`${name}: the worker cannot load the vendored MSAGL (${d.boot}); serve the deck over http(s) or precompute with graph/layout.mjs`); err.boot = true; reject(err); }
        else if (d.error) reject(new Error(d.error));
        else resolve(d.ok);
      };
      w.postMessage(message);
    });
  }
  const abortError = () => { const e = new Error("CracktroGraph: layout aborted"); e.name = "AbortError"; return e; };

  /** Fetches a JSON file (a compiled tour or its spec). */
  async function fetchJson(src) {
    const res = await root.fetch(new URL(src, root.location?.href || "about:blank").href);
    if (!res.ok) throw new Error(`CracktroGraph: ${src}: HTTP ${res.status}`);
    return res.json();
  }

  /** Fetches a layout file, packed (.cgl) or JSON (detected from its bytes), and decodes it with decodeLayout. */
  async function fetchLayout(src) {
    const res = await root.fetch(new URL(src, root.location?.href || "about:blank").href);
    if (!res.ok) throw new Error(`CracktroGraph: ${src}: HTTP ${res.status}`);
    return decodeLayout(await res.arrayBuffer());
  }

  /** Fetches a JSON graph (laid out in the worker) or a precomputed layout, packed or JSON (graph/layout.mjs output). */
  async function load(src, opts = {}) {
    const data = await fetchLayout(src);
    return data && data.format === FORMAT ? validateLayout(data) : layout(data, opts);
  }

  /**
   * Picks the cheapest valid layout: a precomputed `layout` object or `precomputed` URL when it matches `graph` (or when
   * there is no graph to check it against), else a worker layout of `graph` / `src`. A missing or stale precomputed
   * layout is reported through opts.onStale(reason) (default: console.warn) and replaced by a worker layout.
   */
  async function resolve(o, opts = {}) {
    const graph = o.graph || null;
    let pre = o.layout || null, reason = "";
    if (!pre && o.precomputed) {
      try { pre = await fetchLayout(o.precomputed); }
      catch (err) { reason = `cannot load ${o.precomputed}: ${err.message}`; }
    }
    if (pre) {
      validateLayout(pre);
      if (!graph) return pre;
      const want = Object.keys(layoutOptions(opts)).length ? opts : undefined;
      if (!isStale(pre, graph, want)) return pre;
      reason = `${o.precomputed || "the precomputed layout"} is stale (graph or options changed); re-run graph/layout.mjs`;
    }
    if (!graph && !o.src) throw new Error(`CracktroGraph: no layout available${reason ? ` (${reason})` : ""}`);
    if (reason) (opts.onStale || (r => root.console?.warn?.(`CracktroGraph: ${r}; laying out in the worker`)))(reason);
    return graph ? layout(graph, { ...(pre?.options || {}), ...opts }) : load(o.src, opts);
  }

  /**
   * Compiles a tour for a layout in the worker (native MSAGL curves and pageRank). `spec` is a tour spec, a compiled
   * tour or the URL of one (graph/tour.mjs output). A compiled tour is reused while it matches the layout; a stale one is
   * reported through opts.onStale (default: console.warn) and recompiled from its stored spec. When the worker cannot run
   * (no Workers, file://), the tour compiles on the page without MSAGL: polyline geometry and degree ranking.
   */
  async function tour(layoutData, spec, opts = {}) {
    validateLayout(layoutData);
    if (typeof spec === "string") spec = await fetchJson(spec);
    if (spec && spec.format === TOUR_FORMAT) {
      validateTour(spec);
      if (!isTourStale(spec, layoutData)) return spec;
      if (!spec.spec) throw new Error("CracktroGraph.tour: the precomputed tour is stale and stores no spec to recompile");
      (opts.onStale || (r => root.console?.warn?.(`CracktroGraph: ${r}`)))("the precomputed tour is stale (layout changed); recompiling it (re-run graph/tour.mjs)");
      spec = spec.spec;
    }
    const s = normalizeTourSpec(spec);
    try { return await runWorker({ op: "tour", l: layoutData, s }, opts.signal, "tour"); }
    catch (err) {
      if (err.name === "AbortError") throw err;
      // Spec errors rethrow from here too; only an unavailable worker changes the result (no MSAGL on the page).
      return tourSync(null, layoutData, s);
    }
  }

  // ------------------------------------------------------------------------------------------------------------ skins
  /** Skin name or object -> a full skin (objects extend `base`, default "deck"). */
  function resolveSkin(skin) {
    if (!skin) return { name: "deck", ...SKINS.deck };
    if (typeof skin === "string") {
      if (!SKINS[skin]) throw new Error(`CracktroGraph: unknown skin ${skin} (${Object.keys(SKINS).join(", ")})`);
      return { name: skin, ...SKINS[skin] };
    }
    const base = skin.base || "deck";
    if (!SKINS[base]) throw new Error(`CracktroGraph: unknown base skin ${base}`);
    return { ...SKINS[base], ...skin, name: skin.name || `${base}+custom` };
  }
  /** Skin -> CSS custom properties set on the viewer host; deck CSS may override any --cg-* on `.cg`. */
  function skinVars(skin) {
    const v = { "--cg-bg": skin.bg, "--cg-fg": skin.fg, "--cg-node": skin.node, "--cg-stroke": skin.stroke, "--cg-edge": skin.edge, "--cg-edge-opacity": String(skin.edgeOpacity), "--cg-accent": skin.accent, "--cg-font": skin.font };
    (skin.palette || PALETTE).forEach((c, i) => { v[`--cg-p${i}`] = c; });
    return v;
  }
  /** Stable group -> palette slot by first appearance. */
  function groupIndex(nodes) {
    const m = new Map();
    for (const n of nodes) if (n.group != null && !m.has(n.group)) m.set(n.group, m.size);
    return m;
  }

  // ------------------------------------------------------------------------------------------------------------ viewer
  let viewSeq = 0; // per-viewer prefix for SVG ids (image patterns)
  const CSS = `
.cg{position:relative;overflow:hidden;background:var(--cg-bg);color:var(--cg-fg);font-family:var(--cg-font);touch-action:none;outline:none;user-select:none;-webkit-user-select:none;cursor:grab;contain:strict}
.cg:focus-visible{box-shadow:inset 0 0 0 2px var(--cg-accent)}
.cg.drag{cursor:grabbing}
.cg>svg,.cg>canvas{position:absolute;inset:0;width:100%;height:100%;display:block}
.cg .cg-e{fill:none;stroke:var(--cg-edge);stroke-opacity:var(--cg-edge-opacity);vector-effect:non-scaling-stroke;stroke-width:1.25}
.cg .cg-a{fill:var(--cg-edge);fill-opacity:var(--cg-edge-opacity)}
.cg .cg-n{fill:var(--cg-node);stroke:var(--g,var(--cg-stroke));stroke-width:1.5;vector-effect:non-scaling-stroke}
.cg .cg-t{fill:var(--cg-fg);font-size:14px;text-anchor:middle;dominant-baseline:central;pointer-events:none}
.cg .cg-et{fill:var(--cg-fg);font-size:12px;text-anchor:middle;dominant-baseline:central;opacity:.8;pointer-events:none;paint-order:stroke;stroke:var(--cg-bg);stroke-width:3px}
.cg.hl .cg-e,.cg.hl .cg-a,.cg.hl .cg-n,.cg.hl .cg-t,.cg.hl .cg-et{opacity:.15}
.cg.hl .on{opacity:1}
.cg .cg-e.on{stroke:var(--cg-accent);stroke-opacity:1;stroke-width:2}
.cg .cg-a.on{fill:var(--cg-accent);fill-opacity:1}
.cg .cg-n.on{stroke:var(--cg-accent);stroke-width:2.5}
.cg .cg-n.sel{stroke-width:3.5}
.cg .cg-n.cg-ev{stroke-dasharray:5 3}
.cg .cg-pf{fill:var(--cg-node)}
.cg .cg-i{fill:var(--g,var(--cg-stroke));pointer-events:none}
.cg .cg-i.on{fill:var(--cg-accent)}
.cg .cg-tb{paint-order:stroke;stroke:var(--cg-bg);stroke-width:3px}
.cg.hl .cg-i{opacity:.15}
.cg.hl .cg-i.on{opacity:1}
.cg.cg-open:not(.drag){cursor:pointer}
.cg-bar{position:absolute;top:10px;right:10px;display:flex;align-items:center;gap:4px;padding:4px;border:1px solid var(--ui-line,#3d444d);border-radius:8px;background:var(--ui-bg,#151b23cc);color:var(--ui-fg,#9198a1);font:500 12px/1 var(--mono,ui-monospace,monospace);cursor:default;z-index:1}
.cg-bar[hidden]{display:none}
.cg-bar button{min-width:28px;height:28px;padding:0 6px;border:1px solid transparent;border-radius:6px;background:none;color:inherit;font:inherit;cursor:pointer;transition:color .2s,border-color .2s}
.cg-bar button:hover,.cg-bar button:focus-visible{color:var(--ui-hi,#f0f6fc);border-color:var(--ui-line,#3d444d);outline:none}
.cg-bar input{width:150px;height:28px;padding:0 8px;border:1px solid var(--ui-line,#3d444d);border-radius:6px;background:none;color:var(--ui-hi,#f0f6fc);font:inherit}
.cg-bar input:focus{outline:none;border-color:var(--ui-accent,#3fb950)}
.cg-bar small{padding:0 6px;opacity:.8;white-space:nowrap}
.cg-bar button[aria-pressed=true]{color:var(--ui-accent,#3fb950)}
.cg-full .cg-bar{right:auto;left:10px}
.cg-full .cg-bar input{display:none}
.cg-find{position:absolute;top:10px;right:10px;z-index:2;width:min(320px,calc(100% - 20px));box-sizing:border-box;padding:6px;border:1px solid var(--ui-line,#3d444d);border-radius:8px;background:var(--ui-bg,#151b23cc);color:var(--ui-fg,#9198a1);font:500 13px/1.3 var(--mono,ui-monospace,monospace);cursor:default;-webkit-backdrop-filter:blur(6px);backdrop-filter:blur(6px)}
.cg-find[hidden]{display:none}
.cg-find input{display:block;width:100%;box-sizing:border-box;height:32px;padding:0 10px;border:1px solid var(--ui-line,#3d444d);border-radius:6px;background:none;color:var(--ui-hi,#f0f6fc);font:inherit}
.cg-find input:focus{outline:none;border-color:var(--ui-accent,#3fb950)}
.cg-find small{display:block;padding:6px 4px 0;opacity:.85}
.cg-find small:empty{display:none}
.cg-find ol{list-style:none;margin:4px 0 0;padding:0;max-height:50vh;overflow:auto}
.cg-find ol:empty{display:none}
.cg-find li{display:flex;gap:8px;align-items:baseline;padding:5px 6px;border-radius:5px;cursor:pointer;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;color:var(--ui-hi,#f0f6fc)}
.cg-find li span{overflow:hidden;text-overflow:ellipsis}
.cg-find li em{margin-left:auto;font-style:normal;opacity:.6;font-size:11px}
.cg-find li b{color:var(--ui-accent,#3fb950);font-weight:700}
.cg-find li[aria-selected=true],.cg-find li:hover{background:var(--ui-line,#3d444d)}
/* light bands: the graph's own toolbar and search match the deck dock's light chrome */
body.light .cg-bar,body.light .cg-find{--ui-line:#9ea7b3;--ui-bg:#e6eaefee;--ui-fg:#424a53;--ui-hi:#1f2328;--ui-accent:#1a7f37}
body.light .cg-find li[aria-selected=true],body.light .cg-find li:hover{background:#d1d9e0}
.cg-screen{position:fixed;inset:0;display:grid}
.cg-fs{position:fixed;inset:0;z-index:2147483000;display:flex}
.cg-fs>.cg{flex:1 1 auto;width:100%;height:100%}
.cg-sr{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}
@media (prefers-reduced-motion:reduce){.cg *{transition:none!important}}`;
  function injectCss(doc) {
    if (!doc || doc.getElementById("cracktro-graph-css")) return;
    doc.head.appendChild(ui().h("style", { id: "cracktro-graph-css", textContent: CSS }));
  }

  /** The Cracktro UI framework (engine/runtime.js): every viewer and slide element is built with CracktroDeck.h / .s. */
  function ui() {
    const D = root.CracktroDeck;
    if (!D || typeof D.h !== "function" || typeof D.s !== "function") throw new Error("CracktroGraph: load engine/runtime.js first; the graph viewer is built with CracktroDeck.h and CracktroDeck.s");
    return D;
  }

  /** Uniform grid over node boxes for hit-testing and viewport culling. */
  function spatialIndex(nodes) {
    let s = 0;
    for (const n of nodes) s += Math.max(n.w, n.h);
    const cell = Math.max(16, (s / Math.max(1, nodes.length)) * 2);
    const grid = new Map(), key = (i, j) => i * 73856093 ^ j * 19349663;
    nodes.forEach((n, k) => {
      for (let i = Math.floor((n.x - n.w / 2) / cell); i <= Math.floor((n.x + n.w / 2) / cell); i++)
        for (let j = Math.floor((n.y - n.h / 2) / cell); j <= Math.floor((n.y + n.h / 2) / cell); j++) {
          const kk = key(i, j); (grid.get(kk) || grid.set(kk, []).get(kk)).push(k);
        }
    });
    return {
      pick(x, y) {
        const list = grid.get(key(Math.floor(x / cell), Math.floor(y / cell))) || [];
        for (let i = list.length - 1; i >= 0; i--) { const n = nodes[list[i]]; if (Math.abs(x - n.x) <= n.w / 2 && Math.abs(y - n.y) <= n.h / 2) return list[i]; }
        return -1;
      },
    };
  }

  /** Results listed under the full-screen search box; the listed nodes light up (and are framed) as you type. */
  const SEARCH_LIST = 8;
  /** Typing pause (ms) before the full-screen search queries the worker. */
  const SEARCH_DEBOUNCE = 80;

  /**
   * Ranks nodes for a search query with the deck's fuzzy matcher (CracktroDeck.fuzzy, shared with the slide search).
   * `fields[i]` is [label, id] in lowercase (id null when it equals the label). Every whitespace-separated term (at most
   * 8) must match the label or the id inside a bounded window; a term scores fuzzy.score on the label, or 0.8 of that on
   * the id. Returns { count, hits } with the best `limit` hits ({ i, score, marks: label [start, end) windows }), sorted
   * by score, then shorter label, then layout order. Self-contained (bounds and score are passed in), so the search
   * worker runs its source as is.
   */
  function searchRank(fields, q, limit, bounds, score) {
    const terms = String(q || "").toLowerCase().split(/\s+/).filter(Boolean).slice(0, 8);
    if (!terms.length) return { count: 0, hits: [] };
    const hits = [];
    for (let i = 0; i < fields.length; i++) {
      const label = fields[i][0], id = fields[i][1], marks = [];
      let total = 0;
      for (const t of terms) {
        const a = label && bounds(label, t), b = id && bounds(id, t);
        const sa = a ? score(label, a, t.length) : 0, sb = b ? 0.8 * score(id, b, t.length) : 0;
        if (!sa && !sb) { total = 0; break; }
        if (sa) marks.push(a);
        total += Math.max(sa, sb);
      }
      if (total) hits.push({ i, score: total, marks });
    }
    hits.sort((x, y) => y.score - x.score || fields[x.i][0].length - fields[y.i][0].length || x.i - y.i);
    return { count: hits.length, hits: hits.slice(0, Math.max(0, limit)) };
  }

  /**
   * Node search for a viewer: query(q, limit) resolves with searchRank's answer. It runs in a dedicated Web Worker
   * (a Blob holding fuzzy.bounds, fuzzy.score and searchRank, so it loads nothing) that keeps the label index, so the
   * page never scans thousands of labels; queries answer in order (callers drop stale ones by their own count). Without
   * Workers (or if the worker fails) it ranks on the page instead. destroy() terminates the worker.
   */
  function nodeSearch(nodes, fuzzy) {
    const fields = nodes.map(n => { const l = String(n.label ?? n.id).toLowerCase(), id = String(n.id).toLowerCase(); return [l, id === l ? null : id]; });
    const local = (q, limit) => searchRank(fields, q, limit, fuzzy.bounds, fuzzy.score);
    let w = null, url = null, seq = 0, waiting = new Map(), failed = false;
    const fail = () => { failed = true; stop(); for (const [, r] of waiting) r.resolve(local(r.q, r.limit)); waiting.clear(); };
    const stop = () => { w?.terminate(); w = null; if (url) root.URL.revokeObjectURL(url); url = null; };
    const start = () => {
      if (w || failed) return w;
      if (typeof root.Worker !== "function" || !root.Blob || !root.URL?.createObjectURL) { failed = true; return null; }
      const src = `"use strict";const bounds=${fuzzy.bounds};const score=${fuzzy.score};const rank=${searchRank};let fields=[];
onmessage=function(e){const d=e.data;if(d.fields){fields=d.fields;return;}postMessage({seq:d.seq,r:rank(fields,d.q,d.limit,bounds,score)});};`;
      try {
        url = root.URL.createObjectURL(new root.Blob([src], { type: "text/javascript" }));
        w = new root.Worker(url, { name: "cracktro-graph-search" });
      } catch { fail(); return null; }
      w.onerror = (e) => { e.preventDefault?.(); fail(); };
      w.onmessage = (e) => {
        const { seq: s, r } = e.data || {};
        for (const [k, p] of waiting) if (k <= s) { waiting.delete(k); p.resolve(k === s ? r : null); }
      };
      w.postMessage({ fields });
      return w;
    };
    return {
      query(q, limit = SEARCH_LIST) {
        if (!start()) return Promise.resolve(local(q, limit));
        const s = ++seq;
        return new Promise(resolve => { waiting.set(s, { resolve, q, limit }); w.postMessage({ seq: s, q, limit }); });
      },
      destroy() { stop(); for (const [, r] of waiting) r.resolve(null); waiting.clear(); },
    };
  }

  /** Camera fit: center and scale that show box {x,y,w,h} inside a W x H viewport with `pad` px margins, below `top` px. */
  function fitCamera(box, W, H, pad = 24, maxK = 2, top = 0, bottom = 0) {
    const k = Math.max(Math.min((W - pad * 2) / Math.max(box.w, 1), (H - top - bottom - pad * 2) / Math.max(box.h, 1), maxK), 1e-4);
    return { x: box.x + box.w / 2, y: box.y + box.h / 2 - (top - bottom) / 2 / k, k };
  }

  /**
   * Mounts a viewer for `layout` in `el`. Options: renderer (auto|svg|webgl), threshold, skin (name|object),
   * labels ("auto"|"always"|"never"), minLabelPx, maxLabels, controls (false hides the toolbar), search (false removes
   * the full-screen node search), onSelect(node|null),
   * inset ({ top, bottom } in screen px, or a function of the viewer's client rect returning it): bands covered by content overlaid on the viewer
   * (a full-bleed slide's title), kept clear by fitted views and the toolbar; ignored in full screen.
   * Returns { renderer, focus(ids, o), select(id), fit(), zoom(f), caption(text), camera(), visible(), describe(), resize(), destroy() }.
   */
  function view(el, layoutData, opts = {}) {
    const L = validateLayout(layoutData);
    const doc = el.ownerDocument;
    const { h, s: svgEl } = ui();
    injectCss(doc);
    const skin = resolveSkin(opts.skin);
    const host = h("div", { class: "cg", "data-skin": skin.name, tabindex: "0", role: "application", "aria-roledescription": "graph", style: { width: "100%", height: "100%", ...skinVars(skin) } });
    el.appendChild(host);
    const sr = h("div", { class: "cg-sr", "aria-live": "polite" });
    let capText = ""; // the current stop caption: announced to screen readers and returned by describe(), never drawn

    const nodes = L.nodes, edges = L.edges, index = new Map(nodes.map((n, i) => [n.id, i]));
    const groups = groupIndex(nodes);
    const adj = nodes.map(() => []), eAdj = nodes.map(() => []);
    edges.forEach((e, i) => { const a = index.get(e.source), b = index.get(e.target); if (a == null || b == null) return; adj[a].push(b); adj[b].push(a); eAdj[a].push(i); eAdj[b].push(i); });
    const spatial = spatialIndex(nodes);
    const colorOf = (n) => n.color || (n.group != null ? `var(--cg-p${groups.get(n.group) % (skin.palette || PALETTE).length})` : null);
    const seq = ++viewSeq;
    // Decorations (nodeDecor) and Octicons from the runtime's CracktroDeck.aw.icons; an unknown name draws no icon.
    const decor = nodes.map(n => nodeDecor(n, L.options?.padding ?? 10));
    const D = ui(), icons = D.aw?.icons || {};
    const iconOf = nodes.map((n, i) => {
      if (!n.icon || !decor[i].half) return null;
      if (Object.hasOwn(icons, n.icon)) return n.icon;
      root.console?.warn?.(`CracktroGraph: node ${n.id}: unknown icon "${n.icon}" (CracktroDeck.aw.icons)`);
      return null;
    });
    // Evidence nodes: a CracktroDeck.evidence button each, kept in a visually hidden box inside the viewer so the deck's
    // presenter sync finds it and the panel returns focus here; clicking the node (or Enter on it) presses the button.
    const evBox = h("div", { class: "cg-sr" });
    evBox.addEventListener("focusin", () => host.focus({ preventScroll: true }));
    const evBtn = nodes.map(n => {
      if (!n.evidence) return null;
      try {
        const b = D.evidence(n.evidence);
        b.tabIndex = -1; b.setAttribute("aria-label", `Show evidence: ${n.label}`);
        evBox.appendChild(b);
        return b;
      } catch (err) { root.console?.warn?.(`CracktroGraph: node ${n.id}: ${err.message}`); return null; }
    });
    const openable = (i) => i >= 0 && (!!evBtn[i] || (!!nodes[i].evidence && !!opts.onOpen));
    const open = (i) => { if (!openable(i)) return false; evBtn[i]?.click(); opts.onOpen?.(nodes[i]); return true; };

    let W = 1, H = 1, cam = { x: 0, y: 0, k: 1 }, hover = -1, selected = -1, focusSet = null, picked = null, touring = false;
    let fsOverlay = null, fsMark = null, fsReturn = null;
    const reduced = !!root.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
    let kind = chooseRenderer(L, opts.renderer, opts.threshold);
    let R = kind === "webgl" ? webglRenderer() : null;
    if (kind === "webgl" && !R) { kind = "svg"; root.console?.warn?.("CracktroGraph: WebGL unavailable; using SVG"); }
    if (!R) R = svgRenderer();
    const search = h("input", { type: "search", placeholder: "Find node", "aria-label": "Find a node by label or id", spellcheck: false });
    const btn = (label, title, fn) => h("button", { type: "button", title, "aria-label": title, onclick: fn }, label);
    const bar = h("div", { class: "cg-bar", role: "toolbar", "aria-label": "Graph controls" },
      btn("\u2212", "Zoom out", () => zoomAt(0.8)), btn("+", "Zoom in", () => zoomAt(1.25)), btn("Fit", "Fit the whole graph", () => { select(-1); api.focus(null); }),
      search, h("small", { "data-out": "info" }, `${nodes.length} nodes \u00b7 ${kind}`));
    const fsBtn = btn("\u26f6", "Full screen (f)", () => setFullscreen(!fsOverlay));
    fsBtn.setAttribute("aria-pressed", "false");
    if (opts.fullscreen !== false) bar.insertBefore(fsBtn, search);
    if (opts.controls === false) bar.hidden = true;
    host.append(sr, bar, evBox);
    host.dataset.renderer = kind;
    let lastQuery = "", matchAt = -1;
    search.addEventListener("keydown", (e) => {
      e.stopPropagation();
      if (e.key === "Escape") { search.value = ""; search.blur(); host.focus(); return; }
      if (e.key !== "Enter") return;
      e.preventDefault();
      const q = search.value.trim().toLowerCase();
      if (!q) return;
      if (q !== lastQuery) { lastQuery = q; matchAt = -1; }
      // Enter cycles through matches (label or id, case-insensitive) in layout order.
      for (let k = 1; k <= nodes.length; k++) {
        const i = (matchAt + k) % nodes.length, n = nodes[i];
        if (String(n.label).toLowerCase().includes(q) || n.id.toLowerCase().includes(q)) { matchAt = i; select(i, true); return; }
      }
      sr.textContent = `No node matches ${search.value.trim()}`;
    });
    host.setAttribute("aria-label", `Graph with ${nodes.length} nodes and ${edges.length} edges (${L.engine?.algorithm || "precomputed"} layout). Arrow keys pan, plus and minus zoom, 0 fits, Tab selects nodes.`);

    // Full-screen node search: a combobox in the top right corner whose options are the best matches. Typing is
    // debounced and ranked in the search worker (nodeSearch); the listed options are lit and framed as the results
    // update, and the active option (Up/Down or the pointer) is also marked selected. Keys typed here never reach the
    // viewer or the deck.
    const finder = opts.search === false ? null : nodeSearch(nodes, D.fuzzy || { bounds: () => null, score: () => 0 });
    const fq = h("input", { type: "search", placeholder: "Search nodes", autocomplete: "off", spellcheck: false, "aria-label": "Search nodes by label",
      role: "combobox", "aria-autocomplete": "list", "aria-expanded": "false", "aria-controls": `cg${seq}-found`, "aria-keyshortcuts": "/" });
    const fCount = h("small", { "aria-live": "polite" });
    const fList = h("ol", { id: `cg${seq}-found`, role: "listbox", "aria-label": "Matching nodes" });
    const findBox = h("div", { class: "cg-find", role: "search" }, fq, fCount, fList);
    findBox.hidden = true;
    if (finder) host.append(findBox);
    let fHits = [], fSel = -1, fTimer = 0, fSeq = 0, fLit = null;
    const plural = (n, w) => `${n.toLocaleString("en-US")} ${w}${n === 1 ? "" : "es"}`;
    const unlight = () => { if (fLit && focusSet === fLit) { focusSet = null; picked = null; highlight(); } fLit = null; };
    const fPaint = () => {
      [...fList.children].forEach((li, k) => li.setAttribute("aria-selected", String(k === fSel)));
      const li = fList.children[fSel];
      if (li) { fq.setAttribute("aria-activedescendant", li.id); li.scrollIntoView?.({ block: "nearest" }); } else fq.removeAttribute("aria-activedescendant");
      if (fLit && focusSet === fLit) {
        const i = fHits[fSel]?.i;
        if (!(picked && picked.size === 1 && picked.has(i))) { picked = i == null ? null : new Set([i]); highlight(); }
      }
    };
    // Label text with <b>s over the matched windows, built as nodes (never HTML).
    const fMark = (text, marks) => {
      const out = [];
      let at = 0;
      for (const [b, e] of [...marks].sort((x, y) => x[0] - y[0])) {
        const s = Math.max(b, at);
        if (e <= s) continue;
        if (s > at) out.push(text.slice(at, s));
        out.push(h("b", {}, text.slice(s, e)));
        at = e;
      }
      if (at < text.length) out.push(text.slice(at));
      return out;
    };
    const fRender = (q, r) => {
      const count = r?.count || 0;
      fHits = (r?.hits || []).slice(0, SEARCH_LIST); fSel = fHits.length ? 0 : -1;
      fList.replaceChildren(...fHits.map((m, k) => {
        const n = nodes[m.i], text = String(n.label ?? n.id);
        return h("li", { id: `cg${seq}-found-${k}`, role: "option", onpointerdown: (e) => e.preventDefault(), onclick: () => fPick(k), onmousemove: () => { if (fSel !== k) { fSel = k; fPaint(); } } },
          h("span", {}, ...fMark(text, text.toLowerCase().length === text.length ? m.marks : [])), n.group != null ? h("em", {}, String(n.group)) : null);
      }));
      fq.setAttribute("aria-expanded", String(fHits.length > 0));
      fCount.textContent = !q.trim() ? "" : !count ? "No nodes match" : count <= SEARCH_LIST ? `${plural(count, "match")}, highlighted` : `${plural(count, "match")}, top ${SEARCH_LIST} highlighted`;
      if (fHits.length) {
        const set = new Set(fHits.map(m => m.i));
        const same = fLit && focusSet === fLit && set.size === fLit.size && [...set].every(i => fLit.has(i));
        if (!same) { selected = -1; touring = false; fLit = focusSet = set; picked = null; frame(set, { padding: 120 }); }
      } else unlight();
      fPaint();
    };
    const fRun = () => {
      clearTimeout(fTimer); fTimer = 0;
      const q = fq.value, s = ++fSeq;
      if (!q.trim()) { fRender(q, null); return Promise.resolve(); }
      return finder.query(q, SEARCH_LIST).then(r => { if (s === fSeq && r) fRender(q, r); });
    };
    // Picking an option selects that node (lighting its neighbors) and brings it into view at a readable zoom.
    function fPick(k) {
      const m = fHits[k];
      if (!m) return;
      fLit = null;
      select(m.i);
      const n = nodes[m.i];
      setCam({ x: n.x, y: n.y, k: clamp(Math.max(cam.k, 28 / Math.max(n.h, 1)), 1e-4, 4) }, true);
    }
    fq.addEventListener("input", () => { clearTimeout(fTimer); fTimer = setTimeout(fRun, SEARCH_DEBOUNCE); });
    fq.addEventListener("keydown", (e) => {
      e.stopPropagation();
      const k = e.key;
      if (k === "ArrowDown" || k === "ArrowUp") { if (fHits.length) { fSel = (fSel + (k === "ArrowDown" ? 1 : fHits.length - 1)) % fHits.length; fPaint(); } }
      else if (k === "Enter") {
        const typed = fq.value;
        if (fTimer) fRun().then(() => { if (fq.value === typed) fPick(Math.max(0, fSel)); });
        else fPick(Math.max(0, fSel));
      }
      else if (k === "Escape") { if (fq.value) { fq.value = ""; fRun(); } else host.focus({ preventScroll: true }); }
      else return;
      e.preventDefault();
    });
    for (const t of ["keyup", "keypress"]) fq.addEventListener(t, (e) => e.stopPropagation());

    let raf = 0;
    const draw = () => { if (!raf) raf = (root.requestAnimationFrame || (f => setTimeout(f, 16)))(() => { raf = 0; R.draw(); }); };
    // A tour stop can select several nodes at once, so the renderers take an index or a Set.
    function isSel(sel, i) { return sel instanceof Set ? sel.has(i) : i === sel; }
    const active = () => {
      if (focusSet) return focusSet;
      const c = selected >= 0 ? selected : hover;
      if (c < 0) return null;
      const s = new Set([c, ...adj[c]]);
      return s;
    };
    // Nothing selected draws the graph in its unselected (dimmed) state rather than lighting every node.
    const NONE = new Set();
    const highlight = () => { R.highlight(active() || NONE, picked || selected); draw(); };

    // camera
    let anim = 0;
    // Tour moves are much slower than direct manipulation so the audience can follow where the camera goes: a base
    // glide plus time per zoom octave and per screen panned (at the wider zoom), so a deep zoom never snaps.
    const tourDur = (a, c) => {
      const z = Math.abs(Math.log2(c.k / a.k)), d = Math.hypot(c.x - a.x, c.y - a.y) * Math.min(a.k, c.k) / Math.max(W, H, 1);
      return clamp(2200 + 900 * z + 600 * d, 2200, 6000);
    };
    const setCam = (c, animate, dur = 450, done) => {
      root.cancelAnimationFrame?.(anim);
      if (!animate || reduced || !root.requestAnimationFrame) { cam = c; draw(); done?.(); return; }
      const a = { ...cam };
      run([{ dur, at: (e) => { cam = lerpCam(a, c, e); if (e === 1) done?.(); } }]);
    };
    const ease = (p) => p < .5 ? 2 * p * p : 1 - (-2 * p + 2) ** 2 / 2;
    // Zoom interpolates in log space so a large zoom change feels uniform.
    const lerpCam = (a, c, e) => ({ x: a.x + (c.x - a.x) * e, y: a.y + (c.y - a.y) * e, k: Math.exp(Math.log(a.k) + (Math.log(c.k) - Math.log(a.k)) * e) });
    /** Plays eased legs [{ dur (ms), at(e) }] back to back on one animation frame loop; at(1) always runs. */
    const run = (legs) => {
      let i = 0, t0 = root.performance.now();
      const step = (t) => {
        let p = (t - t0) / legs[i].dur;
        while (p >= 1) {
          legs[i].at(1);
          if (++i === legs.length) { R.draw(); return; }
          t0 += legs[i - 1].dur; p = (t - t0) / legs[i].dur;
        }
        legs[i].at(ease(clamp(p, 0, 1)));
        R.draw();
        anim = root.requestAnimationFrame(step);
      };
      anim = root.requestAnimationFrame(step);
    };
    /**
     * Plays one compiled tour stop (tourSync / tour): frames its box and lights its nodes. A path stop with a route first
     * closes in on the route's start, follows the MSAGL edge curves at constant speed while lighting each path node as the
     * camera reaches it, then pulls back to the stop's frame. Reduced motion (or animate: false) jumps to the final view.
     * o.onNode(k, count) fires as the camera lights path node k; o.onArrive() fires once the camera settles on the stop
     * (immediately without animation), never for a stop interrupted by another.
     */
    function playStop(st, o = {}) {
      root.cancelAnimationFrame?.(anim);
      selected = -1; hover = -1; touring = true;
      const ids = (st.nodes || []).map(id => index.get(String(id))).filter(i => i != null);
      const sel = (st.select || []).map(id => index.get(String(id))).filter(i => i != null);
      picked = sel.length ? new Set(sel) : null;
      capText = st.caption || "";
      sr.textContent = [o.position, st.caption].filter(Boolean).join(". ");
      const animate = o.animate !== false;
      // A stop's view is the whole viewer, overlays included, so it ignores insets and padding.
      const shown = st.view && fitCamera(st.view, W, H, 0, 64);
      if (!ids.length) { focusSet = picked; highlight(); const c = shown || fitCamera(L.bbox, W, H, 24, opts.maxFitZoom || 2, barSpace(), insets().bottom); setCam(c, animate, tourDur(cam, c), o.onArrive); return; }
      const end = shown || fitCamera(st.frame, W, H, st.padding ?? o.padding ?? 80, st.zoom ?? o.zoom ?? 2, barSpace(), insets().bottom);
      // Path nodes first: label culling keeps the earliest labels, so a path's ends stay named inside a large group.
      const all = new Set([...(st.path || []).map(id => index.get(String(id))).filter(i => i != null), ...ids, ...sel]), route = st.route;
      if (!route || route.length < 2 || !animate || reduced || !root.requestAnimationFrame) { focusSet = all; highlight(); setCam(end, animate, tourDur(cam, end), o.onArrive); return; }
      const path = (st.path || []).map(id => index.get(String(id))), marks = st.marks || [];
      const near = { x: route[0][0], y: route[0][1], k: clamp(end.k * 3, end.k, Math.max(end.k, st.zoom ?? o.zoom ?? 2)) };
      const at = (u) => { const f = u * (route.length - 1), j = Math.min(route.length - 2, Math.floor(f)), r = f - j; return [route[j][0] + (route[j + 1][0] - route[j][0]) * r, route[j][1] + (route[j + 1][1] - route[j][1]) * r]; };
      let lit = -1;
      const light = (u) => {
        let n = 0;
        while (n < path.length && (marks[n] ?? 1) <= u + 1e-9) n++;
        if (n !== lit) { for (let k = Math.max(lit, 0); k < n; k++) o.onNode?.(k, path.length); lit = n; focusSet = new Set(path.slice(0, Math.max(1, n))); R.highlight(focusSet, picked || -1); }
      };
      const a = { ...cam };
      // Constant on-screen speed (about 250 px/s at the follow zoom), clamped so short hops still read and long ones end.
      const ms = clamp((st.length || 0) * near.k / 0.25, 3000, 9000);
      run([
        { dur: tourDur(a, near), at: (e) => { cam = lerpCam(a, near, e); if (lit < 0) light(0); } },
        { dur: ms, at: (e) => { const [x, y] = at(e); cam = { x, y, k: near.k }; light(e); } },
        { dur: tourDur(near, end), at: (e) => { cam = lerpCam(near, end, e); if (e === 1) { focusSet = all; R.highlight(all, picked || -1); o.onArrive?.(); } } },
      ]);
    }
    const toWorld = (sx, sy) => [(sx - W / 2) / cam.k + cam.x, (sy - H / 2) / cam.k + cam.y];
    // The toolbar floats over the top edge; fitted views start below it.
    // Insets and fitting work in screen px; scaled decks (a transformed slide) need `scale` to place DOM chrome.
    const scale = () => (host.offsetWidth ? W / host.offsetWidth : 1) || 1;
    const barSpace = () => insets().top + (bar.hidden ? 0 : 44 * scale());
    const insets = () => {
      const i = fsOverlay ? null : typeof opts.inset === "function" ? opts.inset(host.getBoundingClientRect()) : opts.inset;
      return { top: Math.max(0, +(i?.top) || 0), bottom: Math.max(0, +(i?.bottom) || 0) };
    };
    // The toolbar sits just inside the overlaid top band.
    const place = () => {
      bar.style.top = `${10 + insets().top / scale()}px`;
    };
    const fit = (animate, dur, done) => setCam(fitCamera(L.bbox, W, H, 24, opts.maxFitZoom || 2, barSpace(), insets().bottom), animate, dur, done);
    /** Frames the nodes in `set`; o: { padding, zoom, animate }. */
    const frame = (set, o = {}) => {
      let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
      for (const i of set) { const n = nodes[i]; x0 = Math.min(x0, n.x - n.w / 2); y0 = Math.min(y0, n.y - n.h / 2); x1 = Math.max(x1, n.x + n.w / 2); y1 = Math.max(y1, n.y + n.h / 2); }
      setCam(fitCamera({ x: x0, y: y0, w: x1 - x0, h: y1 - y0 }, W, H, o.padding ?? 80, o.zoom ?? 2, barSpace(), insets().bottom), o.animate !== false);
    };
    const zoomAt = (f, sx = W / 2, sy = H / 2) => {
      const [wx, wy] = toWorld(sx, sy), k = clamp(cam.k * f, 1e-4, 64);
      cam = { k, x: wx - (sx - W / 2) / k, y: wy - (sy - H / 2) / k };
      draw();
    };

    // interaction
    const pos = (e) => { const r = host.getBoundingClientRect(); return [e.clientX - r.left, e.clientY - r.top]; };
    let drag = null, moved = false;
    const inBar = (e) => !!e.target?.closest?.(".cg-bar, .cg-find");
    const onWheel = (e) => { if (inBar(e)) return; e.preventDefault(); const [x, y] = pos(e); zoomAt(Math.exp(-e.deltaY * (e.deltaMode ? 0.05 : 0.0015)), x, y); };
    const onDown = (e) => { if (e.button || inBar(e)) return; host.setPointerCapture?.(e.pointerId); drag = { p: pos(e), c: { ...cam } }; moved = false; host.classList.add("drag"); };
    const onMove = (e) => {
      const p = pos(e);
      if (drag) {
        const dx = p[0] - drag.p[0], dy = p[1] - drag.p[1];
        if (Math.abs(dx) + Math.abs(dy) > 3) moved = true;
        cam = { ...drag.c, x: drag.c.x - dx / cam.k, y: drag.c.y - dy / cam.k }; draw(); return;
      }
      if (inBar(e)) return;
      const h = spatial.pick(...toWorld(...p));
      if (h !== hover) { hover = h; host.title = h >= 0 ? nodes[h].label : ""; host.classList.toggle("cg-open", openable(h)); if (selected < 0 && !focusSet && !touring) highlight(); }
    };
    const onUp = (e) => {
      if (!drag) return;
      drag = null; host.classList.remove("drag");
      if (!moved) { const i = spatial.pick(...toWorld(...pos(e))); select(i); open(i); }
    };
    const onLeave = () => { if (hover >= 0) { hover = -1; if (selected < 0 && !touring) highlight(); } };
    const onKey = (e) => {
      if (e.target !== host) return;
      const step = 60 / cam.k;
      const k = e.key;
      if (k === "+" || k === "=") zoomAt(1.25);
      else if (k === "-" || k === "_") zoomAt(0.8);
      else if (k === "0") fit(true);
      else if (k === "ArrowLeft") { cam = { ...cam, x: cam.x - step }; draw(); }
      else if (k === "ArrowRight") { cam = { ...cam, x: cam.x + step }; draw(); }
      else if (k === "ArrowUp") { cam = { ...cam, y: cam.y - step }; draw(); }
      else if (k === "ArrowDown") { cam = { ...cam, y: cam.y + step }; draw(); }
      else if (k === "Escape" && selected >= 0) select(-1);
      else if ((k === "Enter" || k === " ") && openable(selected)) open(selected);
      else if (k === "/" && fsOverlay && finder) { fq.focus({ preventScroll: true }); fq.select(); }
      else if ((k === "f" || k === "F") && !e.ctrlKey && !e.metaKey && !e.altKey && opts.fullscreen !== false) setFullscreen(!fsOverlay);
      else if ((k === "]" || k === "[") && nodes.length) {
        // Cycle selection through neighbors of the selected node, else through all nodes in layout order.
        const pool = selected >= 0 && adj[selected].length ? adj[selected] : null;
        if (pool) select(pool[(pool.indexOf(hover) + (k === "]" ? 1 : pool.length - 1)) % pool.length], true);
        else select(((selected < 0 ? -1 : selected) + (k === "]" ? 1 : nodes.length - 1)) % nodes.length, true);
      } else return;
      e.preventDefault(); e.stopPropagation();
    };
    host.addEventListener("wheel", onWheel, { passive: false });
    host.addEventListener("pointerdown", onDown);
    host.addEventListener("pointermove", onMove);
    host.addEventListener("pointerup", onUp);
    host.addEventListener("pointerleave", onLeave);
    host.addEventListener("dblclick", (e) => { if (!inBar(e)) fit(true); });
    host.addEventListener("keydown", onKey);

    function select(i, center) {
      selected = i == null ? -1 : i;
      focusSet = null; picked = null; touring = false;
      highlight();
      const n = nodes[selected];
      sr.textContent = n ? describeNode(selected) : "";
      if (n && center && (Math.abs(n.x - cam.x) * cam.k > W / 2 - 40 || Math.abs(n.y - cam.y) * cam.k > H / 2 - 40)) setCam({ ...cam, x: n.x, y: n.y }, true);
      opts.onSelect?.(n || null);
    }
    const describeNode = (i) => {
      const n = nodes[i], out = adj[i].map(j => nodes[j].label);
      return `${n.label}${n.group != null ? ` (${n.group})` : ""}: ${out.length} neighbor${out.length === 1 ? "" : "s"}${out.length ? ` — ${out.slice(0, 8).join(", ")}${out.length > 8 ? ", …" : ""}` : ""}${openable(i) ? ". Enter shows evidence." : ""}`;
    };

    // theme
    // The WebGL renderer resolves its colors to numbers, so a viewer mounted under another band's scheme (a slide built
    // ahead of time) would keep stale colors; each resize (entering or leaving full screen or the window-sized layer)
    // re-reads them when the host's resolved colors differ. The SVG renderer follows through CSS alone.
    const CG_VARS = ["--cg-bg", "--cg-fg", "--cg-node", "--cg-stroke", "--cg-edge", "--cg-edge-opacity", "--cg-accent", ...(skin.palette || PALETTE).map((_, i) => `--cg-p${i}`)];
    const themeSig = () => { const cs = root.getComputedStyle(host); return [cs.color, cs.fontFamily, ...CG_VARS.map(v => cs.getPropertyValue(v))].join("|"); };
    let themeKey = themeSig();
    const syncTheme = () => { const k = themeSig(); if (k !== themeKey) { themeKey = k; R.theme?.(); } };

    // resize
    const resize = () => {
      const r = host.getBoundingClientRect();
      const first = W === 1 && H === 1, pw = W, ph = H;
      W = Math.max(1, r.width); H = Math.max(1, r.height);
      syncTheme();
      R.resize(); place();
      if (first) { fit(false); return; }
      // Keep the same part of the graph in view when the viewer grows or shrinks (full screen, window resize).
      // The geometric mean of the two ratios makes a resize and its reverse cancel out.
      if (pw > 1 && ph > 1 && W > 1 && H > 1) cam = { ...cam, k: clamp(cam.k * Math.sqrt((W / pw) * (H / ph)), 1e-4, 64) };
      draw();
    };
    const ro = root.ResizeObserver ? new root.ResizeObserver(resize) : null;
    ro?.observe(host);
    resize();
    highlight();

    // full screen
    // Deck slides are scaled with a transform, which traps position:fixed, so the host moves into an overlay on <body>
    // (a comment marks its place) and the overlay asks for native full screen when the browser allows it.
    // Computed colors read "rgb(r, g, b)" or "rgba(r, g, b, a)"; a translucent page background still needs a solid overlay.
    const alpha = (c) => { const m = /^rgba?\(([^)]*)\)$/.exec(c || ""); if (!m) return c && c !== "transparent" ? 1 : 0; const p = m[1].split(/[\s,/]+/).filter(Boolean); return p.length > 3 ? +p[3] : 1; };
    const solid = (c) => { const m = /^rgba?\(([^)]*)\)$/.exec(c); return m ? `rgb(${m[1].split(/[\s,/]+/).filter(Boolean).slice(0, 3).join(", ")})` : c; };
    const onFsChange = () => { if (fsOverlay && fsOverlay.dataset.native && doc.fullscreenElement !== fsOverlay) setFullscreen(false); };
    const onFsKey = (e) => { if (e.key === "Escape" && fsOverlay && !e.defaultPrevented && e.target?.tagName !== "INPUT") { e.preventDefault(); e.stopPropagation(); setFullscreen(false); } };
    // The deck listens for navigation keys on the document; the slide underneath must not change while the overlay is up.
    const fsContain = (e) => e.stopPropagation();
    // The overlay copies the page's look where the viewer sits: its first opaque background up the tree (or a
    // translucent one made solid), its text color and the deck's type and accent tokens.
    const FS_VARS = ["--sans", "--mono", "--display", "--c"];
    const fsStyle = () => {
      const cs = root.getComputedStyle(el);
      let bg = "", tint = "";
      for (let n = el; n && n.nodeType === 1 && !bg; n = n.parentElement) {
        const b = root.getComputedStyle(n).backgroundColor, a = alpha(b);
        if (a >= 1) bg = b; else if (a > 0 && !tint) tint = solid(b);
      }
      const style = { background: bg || tint || "#0d1117", color: cs.color, fontFamily: cs.fontFamily };
      for (const v of FS_VARS) { const x = cs.getPropertyValue(v).trim(); if (x) style[v] = x; }
      return style;
    };
    function setFullscreen(on) {
      on = !!on;
      if (on === !!fsOverlay) return on;
      if (on) {
        const style = fsStyle();
        fsReturn = doc.activeElement;
        fsMark = doc.createComment("cracktro-graph");
        host.before(fsMark);
        fsOverlay = h("div", { class: "cg-fs", role: "dialog", "aria-modal": "true", "aria-label": "Graph, full screen. Escape exits.", style });
        fsOverlay.appendChild(host);
        fsOverlay.addEventListener("keydown", fsContain);
        doc.body.appendChild(fsOverlay);
        doc.addEventListener("keydown", onFsKey, true);
        doc.addEventListener("fullscreenchange", onFsChange);
        const ov = fsOverlay;
        try { ov.requestFullscreen?.()?.then(() => { ov.dataset.native = "1"; }, () => {}); } catch { /* not allowed: the overlay alone fills the window */ }
        host.focus({ preventScroll: true });
      } else {
        const ov = fsOverlay;
        fsOverlay = null;
        doc.removeEventListener("keydown", onFsKey, true);
        doc.removeEventListener("fullscreenchange", onFsChange);
        if (doc.fullscreenElement === ov) doc.exitFullscreen?.()?.catch?.(() => {});
        if (fsMark?.parentNode) fsMark.replaceWith(host); else el.appendChild(host);
        fsMark = null;
        ov.remove();
        (fsReturn && fsReturn.isConnected ? fsReturn : host).focus?.({ preventScroll: true });
        fsReturn = null;
      }
      fsBtn.setAttribute("aria-pressed", String(on));
      const label = on ? "Exit full screen (f or Escape)" : "Full screen (f)";
      fsBtn.title = label; fsBtn.setAttribute("aria-label", label);
      host.classList.toggle("cg-full", on);
      findBox.hidden = !on;
      resize();
      sr.textContent = on ? `Full screen. Press Escape to exit${finder ? ", slash to search nodes" : ""}.` : "Exited full screen.";
      return on;
    }

    // -------------------------------------------------------------------------------------------- SVG renderer
    function svgRenderer() {
      const g = svgEl("g");
      const svg = svgEl("svg", { "aria-hidden": "true" }, g);
      const mk = (tag, attrs, parent, ...kids) => { const e = svgEl(tag, attrs, ...kids); parent.appendChild(e); return e; };
      const defs = mk("defs", {}, g), ge = mk("g", {}, g), ga = mk("g", {}, g), gn = mk("g", {}, g), gt = mk("g", {}, g);
      // One pattern per image URL: the node's own fill shows until (or unless) the image loads, and the image is
      // cover-cropped to the node's box and clipped by its shape. SVG images need no CORS.
      const pats = new Map();
      const patOf = (url) => {
        if (!pats.has(url)) {
          const id = `cg${seq}-img${pats.size}`;
          mk("pattern", { id, width: 1, height: 1, patternContentUnits: "objectBoundingBox" }, defs,
            svgEl("rect", { class: "cg-pf", width: 1, height: 1 }),
            svgEl("image", { href: url, width: 1, height: 1, preserveAspectRatio: "xMidYMid slice" }));
          pats.set(url, id);
        }
        return pats.get(url);
      };
      const eEls = edges.map(e => mk("path", { class: "cg-e", d: e.d }, ge));
      const aEls = edges.map(e => e.arrow ? mk("polygon", { class: "cg-a", points: arrowPoints(e.arrow).join(" ") }, ga) : null);
      const nEls = nodes.map((n, i) => {
        const x = n.x - n.w / 2, y = n.y - n.h / 2;
        const c = colorOf(n), style = { ...(c ? { "--g": c } : {}), ...(n.image ? { fill: `url(#${patOf(n.image)})` } : {}) };
        const base = { class: openable(i) ? "cg-n cg-ev" : "cg-n", style }, title = svgEl("title", { textContent: n.label });
        if (n.shape === "ellipse" || n.shape === "circle" || n.shape === "point") return mk("ellipse", { ...base, cx: n.x, cy: n.y, rx: n.w / 2, ry: n.h / 2 }, gn, title);
        if (n.shape === "diamond") return mk("polygon", { ...base, points: `${n.x},${y} ${x + n.w},${n.y} ${n.x},${y + n.h} ${x},${n.y}` }, gn, title);
        const rr = n.shape === "round" ? Math.min(n.h / 2, 12) : 3;
        return mk("rect", { ...base, x, y, width: n.w, height: n.h, rx: rr, ry: rr }, gn, title);
      });
      const iEls = nodes.map((n, i) => {
        if (!iconOf[i]) return null;
        const d = decor[i], c = colorOf(n), el = D.aw.icon(iconOf[i], n.x + d.ix, n.y + d.iy, d.half * 2, null);
        el.setAttribute("class", "cg-i"); if (c) el.style.setProperty("--g", c);
        gt.appendChild(el);
        return el;
      });
      const tEls = nodes.map((n, i) => {
        if (opts.labels === "never" || n.shape === "point" || !n.label) return null;
        const d = decor[i];
        return mk("text", { class: d.media ? "cg-t cg-tb" : "cg-t", x: n.x + d.lx, y: d.media ? n.y + n.h / 2 + LABEL_BELOW / 2 : n.y, textContent: n.label }, gt);
      });
      const etEls = edges.map(e => { if (!e.label || e.lx == null || opts.labels === "never") return null; return mk("text", { class: "cg-et", x: e.lx, y: e.ly, textContent: e.label }, gt); });
      host.prepend(svg);
      return {
        svg,
        // W and H are screen px; the viewBox maps them onto the (possibly transform-scaled) host.
        resize() { svg.setAttribute("viewBox", `0 0 ${r2(W)} ${r2(H)}`); },
        draw() { g.setAttribute("transform", `translate(${r2(W / 2 - cam.x * cam.k)},${r2(H / 2 - cam.y * cam.k)}) scale(${cam.k})`); },
        highlight(set, sel) {
          host.classList.toggle("hl", !!set);
          const on = (el, v) => el && el.classList.toggle("on", v);
          nodes.forEach((_, i) => { const v = !!set && set.has(i); on(nEls[i], v); on(tEls[i], v); on(iEls[i], v); nEls[i].classList.toggle("sel", isSel(sel, i)); });
          edges.forEach((e, i) => { const v = !!set && set.has(index.get(e.source)) && set.has(index.get(e.target)); on(eEls[i], v); on(aEls[i], v); on(etEls[i], v); });
        },
        destroy() { svg.remove(); },
      };
    }

    // ------------------------------------------------------------------------------------------ WebGL renderer
    function webglRenderer() {
      const canvas = h("canvas", { "aria-hidden": "true" });
      const gl = canvas.getContext("webgl", { antialias: true, premultipliedAlpha: true, alpha: true });
      if (!gl) return null;
      const overlay = h("canvas", { "aria-hidden": "true" });
      const ctx = overlay.getContext("2d");
      host.prepend(canvas, overlay);
      const css = root.getComputedStyle(host);
      const probe = h("canvas").getContext("2d");
      const rgb = (c, fallback = [0.5, 0.5, 0.5]) => {
        if (!c || c === "transparent") return fallback;
        // Resolve var()/color-mix()/currentColor through the host's computed style, then normalize via canvas.
        const tmp = h("i", { style: { color: c } }); host.appendChild(tmp);
        const v = root.getComputedStyle(tmp).color; tmp.remove();
        probe.fillStyle = "#000"; probe.fillStyle = v;
        const s = probe.fillStyle;
        if (s[0] === "#") return [1, 3, 5].map(i => parseInt(s.slice(i, i + 2), 16) / 255);
        const m = s.match(/[\d.]+/g); return m ? m.slice(0, 3).map(x => +x / 255) : fallback;
      };
      // Colors resolve from the host's live computed style; theme() re-reads them when the deck's scheme, band or skin
      // changes (currentColor and var(--c) follow the page), so the canvas matches what the SVG renderer gets from CSS.
      let C, edgeAlpha, palette;
      const readColors = () => {
        C = {
          edge: rgb(css.getPropertyValue("--cg-edge").trim()), node: rgb(css.getPropertyValue("--cg-node").trim(), [0.1, 0.1, 0.1]),
          stroke: rgb(css.getPropertyValue("--cg-stroke").trim()), accent: rgb(css.getPropertyValue("--cg-accent").trim(), [1, .8, .2]),
          fg: css.color, font: css.fontFamily, bg: css.getPropertyValue("--cg-bg").trim(),
        };
        // Labels get a halo in the skin's background, else one that contrasts with the text (light text, dark halo).
        const fg = rgb(C.fg, [1, 1, 1]);
        C.halo = C.bg && C.bg !== "transparent" ? C.bg : 0.2126 * fg[0] + 0.7152 * fg[1] + 0.0722 * fg[2] < 0.5 ? "rgba(255,255,255,.7)" : "rgba(0,0,0,.6)";
        edgeAlpha = +css.getPropertyValue("--cg-edge-opacity") || 0.45;
        palette = (skin.palette || PALETTE).map((_, i) => rgb(css.getPropertyValue(`--cg-p${i}`).trim()));
      };
      readColors();
      const strokeOf = (n) => n.color ? rgb(n.color) : n.group != null ? palette[groups.get(n.group) % palette.length] : C.stroke;

      const compile = (vs, fs) => {
        const p = gl.createProgram();
        for (const [t, s] of [[gl.VERTEX_SHADER, vs], [gl.FRAGMENT_SHADER, fs]]) {
          const sh = gl.createShader(t); gl.shaderSource(sh, s); gl.compileShader(sh);
          if (!gl.getShaderParameter(sh, gl.COMPILE_STATUS)) throw new Error(gl.getShaderInfoLog(sh));
          gl.attachShader(p, sh);
        }
        gl.linkProgram(p);
        if (!gl.getProgramParameter(p, gl.LINK_STATUS)) throw new Error(gl.getProgramInfoLog(p));
        return p;
      };
      const VIEW = "uniform vec3 u_cam;uniform vec2 u_vp;vec4 toClip(vec2 p){vec2 s=(p-u_cam.xy)*u_cam.z/(u_vp*.5);return vec4(s.x,-s.y,0.,1.);}";
      // Lines and arrowheads: position, rgb, alpha, highlight flag.
      const lineProg = compile(`precision highp float;attribute vec2 a_p;attribute vec4 a_c;attribute float a_h;${VIEW}uniform float u_dim;uniform vec3 u_acc;varying vec4 v_c;
void main(){gl_Position=toClip(a_p);float on=step(.5,a_h);vec3 c=mix(a_c.rgb,u_acc,on);float a=mix(a_c.a*(1.-u_dim*.85),1.,on);v_c=vec4(c*a,a);}`,
        "precision mediump float;varying vec4 v_c;void main(){gl_FragColor=v_c;}");
      // Nodes: one quad each; the fragment shader draws the shape with a signed distance and a pixel-wide border.
      // a_tex: atlas cell (u0, v0, span) and mode (0 none, 1 image, 2 icon); a_ib: icon box (dx, dy, half; layout units)
      // and the evidence flag, which dashes the border.
      const nodeProg = compile(`precision highp float;attribute vec2 a_p;attribute vec2 a_uv;attribute vec2 a_sz;attribute float a_s;attribute vec3 a_c;attribute float a_h;attribute vec4 a_tex;attribute vec4 a_ib;${VIEW}uniform float u_dim;uniform vec3 u_acc;
varying vec2 v_uv;varying vec2 v_sz;varying float v_s;varying vec3 v_c;varying float v_a;varying float v_h;varying vec4 v_tex;varying vec4 v_ib;
void main(){gl_Position=toClip(a_p);v_uv=a_uv;v_sz=a_sz*u_cam.z;v_s=a_s;float on=step(.5,a_h);v_c=mix(a_c,u_acc,on);v_a=mix(1.-u_dim*.8,1.,on);v_h=a_h;v_tex=a_tex;v_ib=vec4(a_ib.xyz*u_cam.z,a_ib.w);}`,
        `precision mediump float;varying vec2 v_uv;varying vec2 v_sz;varying float v_s;varying vec3 v_c;varying float v_a;varying float v_h;varying vec4 v_tex;varying vec4 v_ib;uniform vec3 u_fill;uniform sampler2D u_tex;
float box(vec2 p,vec2 b,float r){vec2 q=abs(p)-b+r;return length(max(q,0.))+min(max(q.x,q.y),0.)-r;}
void main(){vec2 h=v_sz*.5;vec2 p=v_uv*h;float d;
if(v_s<.5)d=box(p,h,min(3.,h.y));else if(v_s<1.5)d=box(p,h,min(min(h.x,h.y),12.));
else if(v_s<2.5){vec2 q=p/h;d=(length(q)-1.)*min(h.x,h.y);}
else{vec2 q=abs(p)/h;d=(q.x+q.y-1.)*min(h.x,h.y)*.7071;}
float bw=mix(1.5,3.,step(.5,v_h));float a=1.-smoothstep(-.5,.5,d);if(a<=0.)discard;
float border=smoothstep(-bw-.5,-bw+.5,d);vec3 f=u_fill;
if(v_tex.w>.5&&min(h.x,h.y)>3.){
if(v_tex.w<1.5){vec4 t=texture2D(u_tex,v_tex.xy+(v_uv*.5+.5)*v_tex.z);f=t.rgb+u_fill*(1.-t.a);}
else{vec2 q=(p-v_ib.xy)/max(v_ib.z,.001);if(abs(q.x)<1.&&abs(q.y)<1.)f=mix(f,v_c,texture2D(u_tex,v_tex.xy+(q*.5+.5)*v_tex.z).a);}}
if(v_ib.w>.5)border*=step(.4,fract(atan(p.y,p.x)*min(h.x,h.y)/8.));
vec3 c=mix(f,v_c,border);float al=a*v_a;gl_FragColor=vec4(c*al,al);}`);

      // Geometry
      const { line: lineV, lineEdge, tri: triV, triEdge } = edgeGeometry(L, 8);
      const shapeId = s => s === "round" ? 1 : s === "ellipse" || s === "circle" || s === "point" ? 2 : s === "diamond" ? 3 : 0;
      const QUAD = [[-1, -1], [1, -1], [1, 1], [-1, -1], [1, 1], [-1, 1]];
      const atlas = textureAtlas();
      const nV = new Float32Array(nodes.length * 6 * 2), nUV = new Float32Array(nodes.length * 12), nSz = new Float32Array(nodes.length * 12), nS = new Float32Array(nodes.length * 6), nC = new Float32Array(nodes.length * 18);
      const nT = new Float32Array(nodes.length * 24), nI = new Float32Array(nodes.length * 24);
      // Node stroke colors: one rgb() resolve per distinct color, not per node (thousands of nodes share a few groups).
      const fillStrokes = () => {
        const seen = new Map();
        nodes.forEach((n, i) => {
          const key = n.color || (n.group != null ? `g${groups.get(n.group)}` : "");
          let c = seen.get(key); if (!c) seen.set(key, c = strokeOf(n));
          for (let k = 0; k < 6; k++) nC.set(c, (i * 6 + k) * 3);
        });
      };
      nodes.forEach((n, i) => {
        const s = shapeId(n.shape), t = atlas.cell(i), d = decor[i], ib = [d.ix, d.iy, d.half, openable(i) ? 1 : 0];
        QUAD.forEach(([u, v], k) => {
          const o = i * 6 + k;
          nV[o * 2] = n.x + u * n.w / 2; nV[o * 2 + 1] = n.y + v * n.h / 2;
          nUV[o * 2] = u; nUV[o * 2 + 1] = v; nSz[o * 2] = n.w; nSz[o * 2 + 1] = n.h; nS[o] = s;
          nT.set(t, o * 4); nI.set(ib, o * 4);
        });
      });
      fillStrokes();
      const buf = (data, usage = gl.STATIC_DRAW) => { const b = gl.createBuffer(); gl.bindBuffer(gl.ARRAY_BUFFER, b); gl.bufferData(gl.ARRAY_BUFFER, data, usage); return b; };
      const B = {
        lv: buf(lineV), lh: buf(new Float32Array(lineEdge.length), gl.DYNAMIC_DRAW),
        tv: buf(triV), th: buf(new Float32Array(triEdge.length), gl.DYNAMIC_DRAW),
        nv: buf(nV), nuv: buf(nUV), nsz: buf(nSz), ns: buf(nS), nc: buf(nC), nh: buf(new Float32Array(nodes.length * 6), gl.DYNAMIC_DRAW), nt: buf(nT), ni: buf(nI),
      };
      const attr = (prog, name, b, size) => { const l = gl.getAttribLocation(prog, name); if (l < 0) return; gl.bindBuffer(gl.ARRAY_BUFFER, b); gl.enableVertexAttribArray(l); gl.vertexAttribPointer(l, size, gl.FLOAT, false, 0, 0); };
      // Every edge vertex shares one color, so it is a constant attribute rather than a per-vertex buffer.
      const constant = (prog, name, v) => { const l = gl.getAttribLocation(prog, name); if (l < 0) return; gl.disableVertexAttribArray(l); gl.vertexAttrib4f(l, ...v); };
      let lineColor, triColor;
      const edgeColors = () => { lineColor = [...C.edge, edgeAlpha]; triColor = [...C.edge, Math.min(1, edgeAlpha + .2)]; };
      edgeColors();
      const uniforms = (prog, dim) => {
        gl.useProgram(prog);
        gl.uniform3f(gl.getUniformLocation(prog, "u_cam"), cam.x, cam.y, cam.k);
        gl.uniform2f(gl.getUniformLocation(prog, "u_vp"), W, H);
        gl.uniform1f(gl.getUniformLocation(prog, "u_dim"), dim);
        gl.uniform3fv(gl.getUniformLocation(prog, "u_acc"), C.accent);
        const f = gl.getUniformLocation(prog, "u_fill"); if (f) gl.uniform3fv(f, C.node);
      };
      let dim = 0, hlSet = null;
      let lost = false;
      canvas.addEventListener("webglcontextlost", (e) => { e.preventDefault(); lost = true; });
      const dpr = () => Math.min(root.devicePixelRatio || 1, 2);
      return {
        canvas,
        resize() { const d = dpr(); for (const c of [canvas, overlay]) { c.width = Math.round(W * d); c.height = Math.round(H * d); } },
        theme() {
          readColors(); edgeColors(); fillStrokes();
          if (!lost) { gl.bindBuffer(gl.ARRAY_BUFFER, B.nc); gl.bufferSubData(gl.ARRAY_BUFFER, 0, nC); }
        },
        highlight(set, sel) {
          hlSet = set; dim = set ? 1 : 0;
          const lh = new Float32Array(lineEdge.length), th = new Float32Array(triEdge.length), nh = new Float32Array(nodes.length * 6);
          if (set) {
            const eon = new Uint8Array(edges.length);
            for (const i of set) for (const ei of eAdj[i]) { const e = edges[ei]; if (set.has(index.get(e.source)) && set.has(index.get(e.target))) eon[ei] = 1; }
            lineEdge.forEach((ei, j) => { lh[j] = eon[ei]; }); triEdge.forEach((ei, j) => { th[j] = eon[ei]; });
            for (const i of set) nh.fill(isSel(sel, i) ? 2 : 1, i * 6, i * 6 + 6);
          }
          gl.bindBuffer(gl.ARRAY_BUFFER, B.lh); gl.bufferSubData(gl.ARRAY_BUFFER, 0, lh);
          gl.bindBuffer(gl.ARRAY_BUFFER, B.th); gl.bufferSubData(gl.ARRAY_BUFFER, 0, th);
          gl.bindBuffer(gl.ARRAY_BUFFER, B.nh); gl.bufferSubData(gl.ARRAY_BUFFER, 0, nh);
        },
        draw() {
          if (lost) return;
          gl.viewport(0, 0, canvas.width, canvas.height);
          gl.clearColor(0, 0, 0, 0); gl.clear(gl.COLOR_BUFFER_BIT);
          gl.enable(gl.BLEND); gl.blendFunc(gl.ONE, gl.ONE_MINUS_SRC_ALPHA);
          uniforms(lineProg, dim);
          attr(lineProg, "a_p", B.lv, 2); constant(lineProg, "a_c", lineColor); attr(lineProg, "a_h", B.lh, 1);
          gl.drawArrays(gl.LINES, 0, lineEdge.length);
          if (triEdge.length) { attr(lineProg, "a_p", B.tv, 2); constant(lineProg, "a_c", triColor); attr(lineProg, "a_h", B.th, 1); gl.drawArrays(gl.TRIANGLES, 0, triEdge.length); }
          uniforms(nodeProg, dim);
          attr(nodeProg, "a_p", B.nv, 2); attr(nodeProg, "a_uv", B.nuv, 2); attr(nodeProg, "a_sz", B.nsz, 2); attr(nodeProg, "a_s", B.ns, 1); attr(nodeProg, "a_c", B.nc, 3); attr(nodeProg, "a_h", B.nh, 1);
          attr(nodeProg, "a_tex", B.nt, 4); attr(nodeProg, "a_ib", B.ni, 4);
          atlas.bind(nodeProg);
          gl.drawArrays(gl.TRIANGLES, 0, nodes.length * 6);
          drawLabels();
        },
        destroy() { atlas.destroy(); canvas.remove(); overlay.remove(); gl.getExtension("WEBGL_lose_context")?.loseContext(); },
        atlas: () => atlas.stats(),
      };
      /**
       * One texture for every node image and icon: unique entries (image URL, icon name) get a square cell in a
       * power-of-two atlas (at most 2048 px or MAX_TEXTURE_SIZE). Cells shrink from 128 to 32 px as entries grow; entries
       * past that draw without their image. Icons rasterize at once as alpha masks the shader tints; images load with
       * CORS (crossOrigin anonymous, 8 at a time), are cover-cropped into their cell and uploaded as they arrive. Until
       * then, or if one fails (no CORS headers, 404), the node keeps its plain fill.
       */
      function textureAtlas() {
        const keys = new Map(), slot = nodes.map((n, i) => {
          const k = n.image ? `i:${n.image}` : iconOf[i] ? `o:${iconOf[i]}` : null;
          if (!k) return -1;
          if (!keys.has(k)) keys.set(k, keys.size);
          return keys.get(k);
        });
        const U = keys.size, maxS = Math.min(2048, gl.getParameter(gl.MAX_TEXTURE_SIZE) || 2048);
        const st = { entries: U, cell: 0, size: 0, loaded: 0, failed: 0, dropped: 0 };
        const none = { cell: () => [0, 0, 0, 0], bind() {}, destroy() {}, stats: () => ({ ...st }) };
        if (!U) return none;
        let cell = 128;
        while (cell > 32 && (maxS / cell | 0) ** 2 < U) cell /= 2;
        const per = maxS / cell | 0, cap = per * per;
        st.dropped = Math.max(0, U - cap);
        if (st.dropped) root.console?.warn?.(`CracktroGraph: ${st.dropped} node images or icons do not fit the ${maxS} px texture atlas; those nodes draw without them`);
        const used = Math.min(U, cap), cols = Math.ceil(Math.sqrt(used));
        let S = cell; while (S < cols * cell) S *= 2;
        st.cell = cell; st.size = S;
        const gut = Math.max(2, cell / 32), inner = cell - gut * 2;
        const tex = gl.createTexture();
        gl.bindTexture(gl.TEXTURE_2D, tex);
        gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, S, S, 0, gl.RGBA, gl.UNSIGNED_BYTE, null);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR_MIPMAP_LINEAR);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
        let mip = true, dead = false;
        const scratch = h("canvas", { width: cell, height: cell }), sx = scratch.getContext("2d");
        const put = (j, paint) => {
          sx.clearRect(0, 0, cell, cell);
          paint(sx);
          gl.bindTexture(gl.TEXTURE_2D, tex);
          gl.pixelStorei(gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL, true);
          gl.texSubImage2D(gl.TEXTURE_2D, 0, (j % cols) * cell, (j / cols | 0) * cell, gl.RGBA, gl.UNSIGNED_BYTE, scratch);
          gl.pixelStorei(gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL, false);
          mip = true;
        };
        // Octicons are path lists on their own grid (24, or 16 for a few); aw.icon's scale gives it without private API.
        const grid = (name) => { const m = /scale\(([\d.]+)\)/.exec(D.aw.icon(name, 0, 0, 24, null).getAttribute("transform") || ""); return m ? 24 / +m[1] : 24; };
        const queue = [];
        for (const [k, j] of keys) {
          if (j >= cap) continue;
          const name = k.slice(2);
          if (k[0] === "o") put(j, (c) => {
            const g = grid(name);
            c.save(); c.translate(gut, gut); c.scale(inner / g, inner / g); c.fillStyle = "#fff";
            for (const d of icons[name]) c.fill(new root.Path2D(d));
            c.restore();
          });
          else queue.push([j, name]);
        }
        let active = 0, warned = false;
        const fail = (url, why) => {
          st.failed++;
          if (!warned) { warned = true; root.console?.warn?.(`CracktroGraph: node image ${url} ${why}; nodes keep their plain fill (WebGL needs images served with CORS headers)`); }
        };
        const pump = () => {
          while (!dead && active < 8 && queue.length) {
            const [j, url] = queue.shift(), img = h("img", { crossOrigin: "anonymous", decoding: "async", alt: "" });
            active++;
            img.onload = () => {
              active--;
              if (dead) return;
              try {
                const w = img.naturalWidth, ht = img.naturalHeight, m = Math.min(w, ht);
                put(j, (c) => c.drawImage(img, (w - m) / 2, (ht - m) / 2, m, m, gut, gut, inner, inner));
                st.loaded++; draw();
              } catch (err) { fail(url, `could not be used (${err.message})`); }
              pump();
            };
            img.onerror = () => { active--; if (!dead) { fail(url, "did not load"); pump(); } };
            img.src = url;
          }
        };
        pump();
        return {
          cell(i) {
            const j = slot[i];
            if (j < 0 || j >= cap) return [0, 0, 0, 0];
            return [((j % cols) * cell + gut) / S, ((j / cols | 0) * cell + gut) / S, inner / S, nodes[i].image ? 1 : 2];
          },
          bind(prog) {
            gl.activeTexture(gl.TEXTURE0); gl.bindTexture(gl.TEXTURE_2D, tex);
            if (mip) { gl.generateMipmap(gl.TEXTURE_2D); mip = false; }
            gl.uniform1i(gl.getUniformLocation(prog, "u_tex"), 0);
          },
          destroy() { dead = true; queue.length = 0; gl.deleteTexture(tex); },
          stats: () => ({ ...st }),
        };
      }
      // Labels: only nodes on screen whose box is tall enough to read, capped, highlighted ones first; a label that
      // would overlap one already drawn is skipped, so a large highlighted set stays legible when zoomed out.
      function drawLabels() {
        const d = dpr();
        ctx.setTransform(d, 0, 0, d, 0, 0);
        ctx.clearRect(0, 0, W, H);
        if (opts.labels === "never") return;
        const minPx = opts.minLabelPx ?? 9, max = opts.maxLabels ?? 400;
        const px = 14 * cam.k;
        const always = opts.labels === "always";
        if (!always && px < minPx && !hlSet) return;
        const x0 = cam.x - W / 2 / cam.k, x1 = cam.x + W / 2 / cam.k, y0 = cam.y - H / 2 / cam.k, y1 = cam.y + H / 2 / cam.k;
        const list = [];
        if (hlSet) for (const i of hlSet) list.push(i);
        if (always || px >= minPx) for (let i = 0; i < nodes.length && list.length < max; i++) {
          const n = nodes[i];
          if (n.x + n.w / 2 < x0 || n.x - n.w / 2 > x1 || n.y + n.h / 2 < y0 || n.y - n.h / 2 > y1) continue;
          if (!hlSet || !hlSet.has(i)) list.push(i);
        }
        ctx.textAlign = "center"; ctx.textBaseline = "middle";
        ctx.font = `${clamp(px, 10, 28)}px ${C.font}`;
        ctx.lineWidth = 3; ctx.lineJoin = "round";
        ctx.strokeStyle = C.halo;
        ctx.fillStyle = C.fg;
        const fh = clamp(px, 10, 28), taken = [];
        for (const i of list.slice(0, max)) {
          const n = nodes[i]; if (!n.label || n.shape === "point" && !(hlSet && hlSet.has(i))) continue;
          const sx = (n.x - cam.x) * cam.k + W / 2, sy = (n.y - cam.y) * cam.k + H / 2;
          const big = px >= minPx && n.h * cam.k >= 12, dc = decor[i];
          // Media labels hang below the node; others sit inside it when it is big enough, else just above it.
          const y = dc.media ? sy + n.h * cam.k / 2 + fh / 2 + 3 : big ? sy : sy - n.h * cam.k / 2 - 9;
          const lx = big && !dc.media ? sx + dc.lx * cam.k : sx;
          const hw = ctx.measureText(n.label).width / 2 + 2, hh = fh / 2 + 1;
          if (taken.some(r => Math.abs(r[0] - lx) < r[2] + hw && Math.abs(r[1] - y) < r[3] + hh)) continue;
          taken.push([lx, y, hw, hh]);
          ctx.globalAlpha = hlSet && !hlSet.has(i) ? 0.25 : 1;
          ctx.strokeText(n.label, lx, y); ctx.fillText(n.label, lx, y);
        }
        ctx.globalAlpha = 1;
      }
    }

    const api = {
      el: host, renderer: kind, layout: L,
      fit() { fit(true); },
      zoom(f) { zoomAt(f); },
      select(id) { select(id == null ? -1 : index.get(String(id)) ?? -1, true); },
      /** Highlights `ids` (and, with neighbors: true, their neighbors), then frames them. */
      focus(ids, o = {}) {
        // Entries are node ids or { group } (every node of that group), so a story step can light a whole cluster.
        const list = (ids == null ? [] : [].concat(ids)).flatMap(id => id && typeof id === "object"
          ? nodes.flatMap((n, i) => n.group != null && String(n.group) === String(id.group) ? [i] : [])
          : [index.get(String(id))]).filter(i => i != null);
        selected = -1; picked = null; touring = false;
        if (!list.length) { focusSet = null; highlight(); if (o.fit !== false) fit(true); return; }
        const set = new Set(list);
        if (o.neighbors) for (const i of list) for (const j of adj[i]) set.add(j);
        focusSet = set; highlight();
        frame(set, o);
      },
      /** Plays a compiled tour stop; o: { animate, position (announced before the caption), zoom, padding, onNode(k, count), onArrive() }. */
      play(stop, o) { playStop(stop, o); },
      caption(text) { capText = text || ""; if (text) sr.textContent = text; },
      camera() { return { ...cam }; },
      /** WebGL texture atlas counters ({ entries, cell, size, loaded, failed, dropped }), or null with the SVG renderer. */
      textures() { return R.atlas?.() || null; },
      /** The layout box the viewer shows now ({ x, y, w, h }): paste it into a tour stop's view to open there. */
      visible() { return { x: r2(cam.x - W / 2 / cam.k), y: r2(cam.y - H / 2 / cam.k), w: r2(W / cam.k), h: r2(H / cam.k) }; },
      describe() {
        if (selected >= 0) return describeNode(selected);
        if (capText) return capText;
        return `Graph: ${nodes.length} nodes, ${edges.length} edges, ${L.engine?.algorithm || "precomputed"} layout, ${kind} renderer`;
      },
      resize,
      /** Enters (true), leaves (false) or toggles (no argument) full screen; returns whether it is now full screen. */
      fullscreen(on) { return setFullscreen(on === undefined ? !fsOverlay : on); },
      isFullscreen() { return !!fsOverlay; },
      destroy() {
        setFullscreen(false);
        root.cancelAnimationFrame?.(anim); root.cancelAnimationFrame?.(raf);
        clearTimeout(fTimer); finder?.destroy();
        ro?.disconnect(); R.destroy(); host.remove();
      },
    };
    return api;
  }

  /** Arrowhead triangle [tip, left, right] from [baseX, baseY, tipX, tipY]. */
  function arrowPoints([bx, by, tx, ty], spread = 0.5) {
    const dx = tx - bx, dy = ty - by;
    return [[tx, ty], [r2(bx - dy * spread), r2(by + dx * spread)], [r2(bx + dy * spread), r2(by - dx * spread)]];
  }

  // ------------------------------------------------------------------------------------------------------------ slide
  /**
   * A deck slide that lays out (or loads) a graph on first entry and mounts a viewer.
   * o: { id, title, graph | layout | precomputed | src (see resolve()), options (layout options), skin, renderer, threshold, story: [{ focus, neighbors,
   *      caption, zoom }], tour (a tour spec, compiled tour or its URL; see tour(); replaces story),
   *      onStop(stop, index) when the camera settles on a tour stop, onNode(k, count, index) as a stop's path lights node k
   *      (hooks for sound or narration), bleed (the viewer fills the slide and the title floats over it), screen (while the
   *      slide is active the viewer fills the whole window, under the slide's content and the deck chrome), inset (see
   *      view(); for content a host overlays on an embedded viewer), controls (default false: the deck's own dock
   *      already zooms, searches and goes full screen; true shows the graph toolbar), notes, group, className, embed }.
   */
  function slide(o) {
    const doc = root.document;
    if (!o || !o.id) throw new Error("CracktroGraph.slide: id is required");
    if (!o.graph && !o.layout && !o.src && !o.precomputed) throw new Error("CracktroGraph.slide: pass graph, layout, precomputed or src");
    injectCss(doc);
    const { h } = ui();
    const status = h("p", { role: "status", style: "position:absolute;inset:auto 0 0 0;margin:0;opacity:.7;font:14px var(--mono, monospace);" });
    // bleed: the viewer fills the whole slide and the title floats over it (large graphs get every pixel).
    const bleed = !!o.bleed;
    const box = h("div", { style: bleed ? "position:absolute;inset:0;display:grid;" : "min-height:0;position:relative;" }, status);
    const title = o.title ? h("h2", {
      style: bleed
        ? "position:absolute;top:0;left:0;z-index:1;margin:0;padding:40px 56px 0;max-width:60%;pointer-events:none;font:700 44px/1.1 var(--display, var(--sans));text-shadow:0 2px 12px rgba(0,0,0,.85);"
        : "margin:0;font:700 44px/1.1 var(--display, var(--sans));",
    }, o.title) : null;
    const el = h(o.embed ? "div" : "section", {
      class: `${o.embed ? "cg-embed" : "slide cg-slide"}${bleed ? " cg-bleed" : ""} ${o.className || ""}`.trim(),
      style: bleed
        ? "position:relative;box-sizing:border-box;height:100%;padding:0;overflow:hidden;"
        : `display:grid;grid-template-rows:${o.title ? "auto 1fr" : "1fr"};gap:10px;padding:${o.embed ? "0" : "56px 56px 36px"};box-sizing:border-box;height:100%;`,
    }, title, box);
    // Overlaid bands the viewer keeps clear: o.inset, else the floating title's height in a bleed slide.
    const inset = o.inset ?? (bleed && title ? () => ({ top: title.getBoundingClientRect().bottom - box.getBoundingClientRect().top }) : undefined);
    const story = o.story || [];
    // A tour opens in its start state (step -1), so every stop, the first included, is one → press of the slide.
    let v = null, step = o.tour ? -1 : 0, pending = null, ctrl = null, compiled = null, prep = null, active = false;
    // Stop count before the tour compiles comes from its spec; a tour URL counts once loaded.
    const count = () => !o.tour ? story.length : compiled ? compiled.stops.length
      : Array.isArray(o.tour) ? o.tour.length : (o.tour.stops || []).length || 1;
    const apply = (animate = true) => {
      if (!v) return;
      // Step -1 is the tour's start state (spec.start: view, selection, caption), else the whole graph with nothing lit.
      if (o.tour) { const st = compiled?.stops[step]; if (step < 0) v.play(compiled?.start || { kind: "overview", nodes: [] }, { position: compiled?.start ? "Start" : "Whole graph", animate }); else if (st) { const i = step; v.play(st, { animate, position: `Stop ${i + 1} of ${compiled.stops.length}`, onNode: o.onNode && ((k, n) => o.onNode(k, n, i)), onArrive: o.onStop && (() => o.onStop(st, i)) }); } return; }
      const s = story[step];
      if (!s) { v.focus(null); v.caption(""); return; }
      v.focus(s.focus ?? null, { neighbors: s.neighbors, zoom: s.zoom });
      v.caption(s.caption || "");
    };
    // Loading is lazy and split in two: prefetch() fetches and decodes the layout and compiles the tour (no DOM, no
    // WebGL), and ensure() builds the viewer from that data on entry. release() destroys the viewer (WebGL context,
    // textures, DOM) but keeps the data, so the next entry rebuilds it without fetching again.
    const prefetch = () => {
      if (prep) return prep;
      ctrl = root.AbortController ? new root.AbortController() : null;
      const signal = ctrl?.signal;
      return prep = (async () => {
        const data = await resolve(o, { ...o.options, signal, onStale: (r) => { status.textContent = "Laying out graph (precomputed layout is stale)…"; root.console?.warn?.(`CracktroGraph: ${r}`); } });
        const t = o.tour ? await tour(data, o.tour, { signal }) : null;
        if (t) { compiled = t; step = Math.min(step, compiled.stops.length - 1); }
        return data;
      })().catch(err => { prep = null; throw err; });
    };
    const ensure = () => pending ||= (async () => {
      if (!v) status.textContent = "Laying out graph…";
      const data = await prefetch();
      status.textContent = "";
      if (!v) v = view(box, data, { skin: o.skin, renderer: o.renderer, threshold: o.threshold, labels: o.labels, inset, controls: o.controls ?? false });
      // The first state shows at once: the tour opens in it rather than flying in from the fitted graph.
      apply(false);
      return v;
    })().catch(err => {
      pending = null;
      if (err.name !== "AbortError") { status.textContent = `Graph failed: ${err.message}`; root.console?.error?.(err); }
    });
    const release = () => {
      if (!v || active) return false;
      v.destroy();
      v = null; pending = null;
      return true;
    };
    // The deck announces every slide change (cracktro:slide): a neighbour of this slide prefetches its data, and once
    // the deck is two or more slides away a WebGL viewer is released (o.release: true releases any viewer, false none).
    const distance = (i) => {
      const own = el.closest?.(".slide"), all = own?.parentElement?.children;
      return all && typeof i === "number" ? Math.abs(Array.prototype.indexOf.call(all, own) - i) : -1;
    };
    root.addEventListener?.("cracktro:slide", (e) => {
      const d = distance(e.detail?.index);
      if (d === 1) prefetch().catch(() => {});
      else if (d > 1 && (o.release ?? v?.renderer === "webgl")) release();
    });
    // screen: while active, the viewer moves to a window-sized layer just under the deck's stage (above its backdrop),
    // so it fills the screen whatever the slide's letterboxing; the stage lets pointer events through to it.
    let layer = null, mark = null, held = [];
    const toScreen = () => {
      const stage = o.screen && !layer ? el.closest(".stage") : null;
      if (!stage) return;
      layer = h("div", { class: `cg-screen${stage.classList.contains("cracktro-stage-only") ? " cracktro-stage-only" : ""}`, "data-graph": o.id });
      mark = doc.createComment("cracktro-graph-screen");
      box.before(mark);
      box.style.height = "100%";
      layer.appendChild(box);
      stage.before(layer);
      held = [stage, el.closest(".slide")].filter(Boolean).map(n => [n, n.style.pointerEvents]);
      for (const [n] of held) n.style.pointerEvents = "none";
    };
    const fromScreen = () => {
      if (!layer) return;
      box.style.height = "";
      mark.replaceWith(box);
      layer.remove();
      for (const [n, pe] of held) n.style.pointerEvents = pe;
      layer = mark = null; held = [];
    };
    const s = {
      id: o.id, group: o.group || "graph", el, notes: o.notes, reading: o.reading, header: o.header,
      get viewer() { return v; },
      ready: () => ensure(),
      // Like other stepped slides: entering forward starts before the first step, backward on the last.
      enter(dir) {
        active = true;
        toScreen();
        if (dir != null) { const first = o.tour ? -1 : 0; step = dir < 0 ? Math.max(first, count() - 1) : first; if (v && (!o.tour || compiled)) apply(); }
        ensure();
      },
      leave() { active = false; if (!v) { ctrl?.abort(); pending = null; } else v.fullscreen(false); fromScreen(); },
      // Fetches and decodes the layout and tour without building the viewer; the deck calls it from a neighbouring slide.
      prefetch: () => prefetch().then(() => undefined),
      // Destroys an idle viewer (WebGL context, textures, DOM) and keeps its data; false while active or not built.
      release,
      get tour() { return compiled; },
      onNext() { if (step < count() - 1) { step++; apply(); return true; } return false; },
      onPrev() { if (step > (o.tour ? -1 : 0)) { step--; apply(); return true; } return false; },
      describe() { return v?.describe(); },
    };
    if (o.tour) s.steps = () => [step + 1, count()];
    else if (story.length > 1) s.steps = () => [step, count() - 1];
    // The focused viewer keeps ←/→ for panning, so the deck dock shows step buttons for the tour.
    if (s.steps) s.stepNav = true;
    return s;
  }

  return {
    FORMAT, FORMAT_VERSION, MSAGL_VERSION, SELF_URL, SHAPES, MASCOTS, ALGORITHMS, ROUTINGS, DIRECTIONS, PALETTE, SKINS, LAYERED_MAX, BUNDLED_MAX, WEBGL_THRESHOLD,
    normalize, chooseAlgorithm, chooseRouting, chooseRenderer, estimateText, sizeNodes, curvePath, simplifyLine, pathPoints, bounds,
    layoutSync, layout, workerSource, load, resolve, TOUR_FORMAT, TOUR_VERSION, tourSync, tour, tourKey, isTourStale, validateTour, normalizeTourSpec, edgeCurve, graphKey, isStale, layoutOptions, validateLayout, resolveSkin, skinVars, groupIndex, spatialIndex, fitCamera,
    arrowPoints, view, slide, injectCss, searchRank, nodeSearch, SEARCH_LIST, SEARCH_DEBOUNCE, encodeLayout, decodeLayout, isPacked, fetchLayout, edgeGeometry,
  };
});
