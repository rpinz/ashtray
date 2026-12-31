let navigationBeforeSwap;

document.addEventListener("DOMContentLoaded", function () {
  const navigation = document.getElementById("target-navigation");
  if (navigation && window.matchMedia("(max-width: 900px)").matches) navigation.open = false;
});

document.addEventListener("htmx:beforeSwap", function (event) {
  const navigation = event.detail.target;
  if (!navigation || navigation.id !== "target-navigation") return;
  const controls = Array.from(navigation.querySelectorAll("summary, a, button, select, input"));
  const focused = controls.indexOf(document.activeElement);
  const select = navigation.querySelector("select");
  navigationBeforeSwap = {previous: navigation, open: navigation.open, focused, selection: select && select.value};
});

document.addEventListener("htmx:afterSettle", function () {
  if (!navigationBeforeSwap) return;
  const navigation = document.getElementById("target-navigation");
  if (!navigation || navigation === navigationBeforeSwap.previous) return;
  navigation.open = navigationBeforeSwap.open;
  const select = navigation.querySelector("select");
  if (select && navigationBeforeSwap.selection !== null) select.value = navigationBeforeSwap.selection;
  if (navigationBeforeSwap.focused >= 0) {
    const controls = navigation.querySelectorAll("summary, a, button, select, input");
    const control = controls[navigationBeforeSwap.focused];
    if (control) control.focus({preventScroll: true});
  }
  navigationBeforeSwap = undefined;
});

document.addEventListener("htmx:beforeRequest", function (event) {
  const slot = event.detail.elt.closest(".history-compare-slot");
  if (!slot) return;
  slot.querySelector("[data-history-status]").textContent = "Loading chart...";
  slot.querySelector(".history-retry").hidden = true;
});

function showHistoryError(event) {
  const overview = event.detail.elt.closest("[data-overview]");
  if (overview) {
    overview.querySelector("[data-overview-status]").textContent = "Could not refresh RRD history; retrying automatically.";
    return;
  }
  const slot = event.detail.elt.closest(".history-compare-slot");
  if (!slot) return;
  slot.querySelector("[data-history-status]").textContent = "Could not load this chart. Retry or open the range.";
  slot.querySelector(".history-retry").hidden = false;
}

document.addEventListener("htmx:responseError", showHistoryError);
document.addEventListener("htmx:sendError", showHistoryError);
document.addEventListener("htmx:timeout", showHistoryError);

function updateComparisonScale(comparison) {
  const shared = comparison.querySelector("[data-comparison-scale]").value === "shared";
  const panels = Array.from(comparison.querySelectorAll(".history-panel-embedded"));
  const tolerance = Number(comparison.dataset.unisonTolerance);
  const ordered = panels.filter(panel => panel.dataset.hasMedian === "true").map(panel => Number(panel.dataset.medianMaximum)).sort((a, b) => a - b);
  const median = ordered[Math.floor((ordered.length - 1) / 2)];
  const inUnison = panel => {
    if (!(tolerance > 1)) return true;
    const value = Number(panel.dataset.medianMaximum);
    return panel.dataset.hasMedian === "true" && value >= median / tolerance && value <= median * tolerance;
  };
  const eligible = panels.filter(panel => panel.dataset.hasLatency === "true" && inUnison(panel)).map(panel => Number(panel.dataset.historyScale));
  const maximum = eligible.length ? Math.max(...eligible) : 1;
  for (const panel of panels) {
    const own = Number(panel.dataset.historyScale);
    const scale = shared && (panel.dataset.hasLatency !== "true" || inUnison(panel)) ? maximum : own;
    const logarithmic = panel.dataset.historyLogarithmic === "true";
    let floor = 0;
    if (logarithmic) {
      floor = scale > 10 ? 1 : 0.1;
      if (scale < floor) floor = scale * 0.99 || Number.MIN_VALUE;
      if (floor >= scale) floor = Number.MIN_VALUE;
      const ownFloor = Number(panel.dataset.historyFloor);
      const range = Math.log(scale) - Math.log(floor);
      const factor = (Math.log(own) - Math.log(ownFloor)) / range;
      const offset = 90 * (1 - factor) + 85 * (Math.log(floor) - Math.log(ownFloor)) / range;
      panel.querySelector("[data-history-latency]").setAttribute("transform", `translate(0 ${offset}) scale(1 ${factor})`);
    } else {
      panel.querySelector("[data-history-latency]").setAttribute("transform", `translate(0 90) scale(1 ${own / scale}) translate(0 -90)`);
    }
    panel.querySelectorAll("[data-scale-minimum]").forEach(node => { node.textContent = Number(floor.toPrecision(4)).toString(); });
    panel.querySelectorAll("[data-scale-maximum]").forEach(node => { node.textContent = Number(scale.toPrecision(4)).toString(); });
    panel.querySelectorAll("[data-scale-fraction]").forEach(node => {
      const fraction = Number(node.dataset.scaleFraction);
      const value = logarithmic ? (fraction === 0 ? floor : fraction === 1 ? scale : Math.exp(Math.log(floor) + (Math.log(scale) - Math.log(floor)) * fraction)) : scale * fraction;
      node.textContent = Number(value.toPrecision(4)).toString();
    });
  }
}

document.addEventListener("change", function (event) {
  if (event.target.matches("[data-comparison-scale]")) updateComparisonScale(event.target.closest(".history-compare"));
});

document.addEventListener("htmx:afterSettle", function (event) {
  const comparison = event.target.closest(".history-compare");
  if (comparison) updateComparisonScale(comparison);
});

function inspectHistoryPoint(point) {
  const graph = point.closest("[data-history-inspect]");
  graph.dataset.inspectIndex = point.dataset.index;
  const cursor = graph.querySelector("[data-history-cursor]");
  cursor.setAttribute("x1", point.dataset.x);
  cursor.setAttribute("x2", point.dataset.x);
  cursor.setAttribute("visibility", "visible");
  graph.closest(".history-panel").querySelector("[data-history-inspection]").textContent = point.dataset.description;
}

document.addEventListener("pointerover", function (event) {
  const point = event.target.closest("[data-inspect-point]");
  if (point) inspectHistoryPoint(point);
});

document.addEventListener("keydown", function (event) {
  const graph = event.target.closest("[data-history-inspect]");
  if (!graph || !["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
  const points = graph.querySelectorAll("[data-inspect-point]");
  if (!points.length) return;
  const current = graph.dataset.inspectIndex === undefined ? -1 : Number(graph.dataset.inspectIndex);
  let index = current;
  if (event.key === "ArrowLeft") index = Math.max(0, current - 1);
  if (event.key === "ArrowRight") index = Math.min(points.length - 1, current + 1);
  if (event.key === "Home") index = 0;
  if (event.key === "End") index = points.length - 1;
  inspectHistoryPoint(points[index]);
  event.preventDefault();
});

let historyDrag;

function historyDragX(event, drag) {
  return Math.max(0, Math.min(1, (event.clientX - drag.left) / drag.width));
}

document.addEventListener("pointerdown", function (event) {
  const graph = event.target.closest("[data-zoom-start]");
  if (!graph || !event.isPrimary || event.button !== 0) return;
  const bounds = graph.getBoundingClientRect();
  if (bounds.width <= 0) return;
  historyDrag = {graph, pointer: event.pointerId, left: bounds.left, width: bounds.width};
  historyDrag.start = historyDragX(event, historyDrag);
});

document.addEventListener("pointermove", function (event) {
  if (!historyDrag || event.pointerId !== historyDrag.pointer) return;
  const end = historyDragX(event, historyDrag);
  const selection = historyDrag.graph.querySelector("[data-history-selection]");
  selection.setAttribute("x", 300 * Math.min(historyDrag.start, end));
  selection.setAttribute("width", 300 * Math.abs(historyDrag.start - end));
  selection.setAttribute("visibility", "visible");
});

document.addEventListener("pointercancel", function (event) {
  if (!historyDrag || event.pointerId !== historyDrag.pointer) return;
  historyDrag.graph.querySelector("[data-history-selection]").setAttribute("visibility", "hidden");
  historyDrag = undefined;
});

document.addEventListener("pointerup", function (event) {
  if (!historyDrag || event.pointerId !== historyDrag.pointer) return;
  const drag = historyDrag;
  historyDrag = undefined;
  drag.graph.querySelector("[data-history-selection]").setAttribute("visibility", "hidden");
  const end = historyDragX(event, drag);
  if (Math.abs(drag.start - end) * drag.width < 8) return;
  const first = Number(drag.graph.dataset.zoomStart);
  const last = Number(drag.graph.dataset.zoomEnd);
  const start = Math.floor(first + Math.min(drag.start, end) * (last - first));
  const until = Math.min(Number(drag.graph.dataset.zoomMaxEnd), Math.ceil(first + Math.max(drag.start, end) * (last - first)));
  const zoom = until - start;
  if (zoom < 1 || zoom > 315360000 || until <= zoom) return;
  const url = drag.graph.dataset.zoomBase + "&until=" + until + "&zoom=" + zoom;
  if (window.htmx && document.getElementById("history")) {
    window.htmx.ajax("GET", url, {target: "#history", swap: "innerHTML show:top"});
  } else {
    window.location.assign(url);
  }
});
