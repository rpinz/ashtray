(function () {
  const key = "ashtray-ui-view";
  const themeKey = "ashtray-ui-theme";
  const root = document.documentElement;
  const overviewDetails = new Map();
  let view = "modern";
  let theme = "dark";
  try {
    if (localStorage.getItem(key) === "legacy") view = "legacy";
    if (view === "legacy") theme = "light";
    const storedTheme = localStorage.getItem(themeKey);
    theme = storedTheme === "light" || storedTheme === "dark" ? storedTheme : (view === "legacy" ? "light" : "dark");
    if (storedTheme !== theme) localStorage.setItem(themeKey, theme);
  } catch (_) {}
  root.dataset.view = view;
  root.dataset.theme = theme;

  function legacyHistoryURL(path) {
    const url = new URL(path, window.location.href);
    url.searchParams.set("compare", "1");
    return url.pathname + url.search + url.hash;
  }

  function update() {
    root.dataset.view = view;
    root.dataset.theme = theme;
    document.querySelectorAll("[data-view-choice]").forEach(function (button) {
      button.setAttribute("aria-pressed", String(button.dataset.viewChoice === view));
    });
    document.querySelectorAll("[data-theme-choice]").forEach(function (button) {
      button.setAttribute("aria-pressed", String(button.dataset.themeChoice === theme));
    });
    document.querySelectorAll("a[data-legacy-history]").forEach(function (link) {
      if (!link.dataset.singleRangeHref) link.dataset.singleRangeHref = link.getAttribute("href");
      link.setAttribute("href", view === "legacy" ? legacyHistoryURL(link.dataset.singleRangeHref) : link.dataset.singleRangeHref);
    });
    document.querySelectorAll("details.view-details").forEach(function (details) {
      if (details.dataset.detailsView === view) return;
      const overview = details.closest("[data-overview][id]");
      details.open = view === "modern" || (overview && overviewDetails.get(overview.id) === true);
      details.dataset.detailsView = view;
    });
  }

  function loadFirstLegacyRange() {
    if (view !== "legacy" || !window.htmx) return;
    document.querySelectorAll(".history-compare-grid").forEach(function (grid) {
      const first = grid.firstElementChild;
      if (first && first.matches(".history-compare-slot") && !first.dataset.legacyStarted) {
        window.htmx.trigger(first, "intersect");
      }
    });
  }

  document.addEventListener("DOMContentLoaded", function () {
    const bar = document.createElement("nav");
    bar.className = "view-switcher";
    bar.setAttribute("aria-label", "Display settings");
    const viewGroup = document.createElement("div");
    viewGroup.className = "view-switcher-group";
    viewGroup.setAttribute("role", "group");
    viewGroup.setAttribute("aria-label", "Layout");
    const label = document.createElement("span");
    label.textContent = "View";
    viewGroup.appendChild(label);
    ["modern", "legacy"].forEach(function (choice) {
      const button = document.createElement("button");
      button.type = "button";
      button.dataset.viewChoice = choice;
      button.textContent = choice === "modern" ? "Modern" : "Legacy";
      button.addEventListener("click", function () {
        view = choice;
        try { localStorage.setItem(key, view); } catch (_) {}
        update();
        loadFirstLegacyRange();
      });
      viewGroup.appendChild(button);
    });
    bar.appendChild(viewGroup);
    const themeGroup = document.createElement("div");
    themeGroup.className = "view-switcher-group";
    themeGroup.setAttribute("role", "group");
    themeGroup.setAttribute("aria-label", "Color theme");
    const themeLabel = document.createElement("span");
    themeLabel.textContent = "Theme";
    themeGroup.appendChild(themeLabel);
    ["dark", "light"].forEach(function (choice) {
      const button = document.createElement("button");
      button.type = "button";
      button.dataset.themeChoice = choice;
      button.textContent = choice === "dark" ? "Dark" : "Light";
      button.addEventListener("click", function () {
        theme = choice;
        try { localStorage.setItem(themeKey, theme); } catch (_) {}
        update();
      });
      themeGroup.appendChild(button);
    });
    bar.appendChild(themeGroup);
    document.body.prepend(bar);

    const workspace = document.querySelector("body > .dashboard-workspace");
    const header = document.querySelector("body > .site-header");
    if (workspace && header && header.querySelector("h1")) {
      const heading = document.createElement("header");
      heading.className = "legacy-page-heading";
      const label = document.createElement("p");
      label.textContent = "Network latency and packet loss";
      const title = document.createElement("h1");
      heading.append(title, label);
      workspace.before(heading);
      document.body.classList.add("has-legacy-heading");
      const updateTitle = function () {
        const current = header.querySelector("h1");
        if (current && title.textContent !== current.textContent) title.textContent = current.textContent;
      };
      updateTitle();
      new MutationObserver(updateTitle).observe(header, {subtree: true, childList: true, characterData: true});
    }
    update();
  });

  document.addEventListener("htmx:afterSettle", function () {
    update();
    loadFirstLegacyRange();
  });
  document.addEventListener("htmx:beforeSwap", function (event) {
    const target = event.detail.target;
    if (view !== "legacy" || !target.matches("[data-overview][id]")) return;
    const details = target.querySelector("details.view-details");
    if (details) overviewDetails.set(target.id, details.open);
  });
  document.addEventListener("htmx:load", function () {
    window.setTimeout(loadFirstLegacyRange, 0);
  });
  document.addEventListener("htmx:beforeRequest", function (event) {
    if (event.detail.elt.matches(".history-compare-slot")) event.detail.elt.dataset.legacyStarted = "true";
  });
  document.addEventListener("htmx:configRequest", function (event) {
    if (view === "legacy" && event.detail.elt.matches("a[data-legacy-history]")) {
      event.detail.path = legacyHistoryURL(event.detail.path);
    }
  });

  function positionHelp(help) {
    const text = help.querySelector(".context-help-text");
    text.style.removeProperty("left");
    text.style.removeProperty("right");
    text.style.removeProperty("top");
    text.style.removeProperty("bottom");
    if (!window.matchMedia("(min-width: 901px)").matches) return;
    const bounds = text.getBoundingClientRect();
    if (bounds.left < 8) { text.style.left = "0"; text.style.right = "auto"; }
    if (bounds.right > window.innerWidth - 8) { text.style.left = "auto"; text.style.right = "0"; }
    if (bounds.bottom > window.innerHeight - 8 && bounds.height < help.getBoundingClientRect().top) {
      text.style.top = "auto";
      text.style.bottom = "100%";
    }
  }
  ["pointerover", "focusin"].forEach(function (type) {
    document.addEventListener(type, function (event) {
      const help = event.target.closest(".context-help");
      if (help) positionHelp(help);
    });
  });
  document.addEventListener("click", function (event) {
    const trigger = event.target.closest(".context-help-trigger");
    const current = trigger && trigger.closest(".context-help");
    document.querySelectorAll(".context-help-open").forEach(function (help) {
      if (help !== current) help.classList.remove("context-help-open");
    });
    if (current) {
      current.classList.remove("context-help-dismissed");
      current.classList.toggle("context-help-open");
      positionHelp(current);
    }
  });
  document.addEventListener("keydown", function (event) {
    if (event.key !== "Escape") return;
    document.querySelectorAll(".context-help-open, .context-help:hover, .context-help:focus-within").forEach(function (help) {
      help.classList.remove("context-help-open");
      help.classList.add("context-help-dismissed");
    });
  });
  ["pointerout", "focusout"].forEach(function (type) {
    document.addEventListener(type, function (event) {
      const help = event.target.closest(".context-help");
      if (help && (!(event.relatedTarget instanceof Node) || !help.contains(event.relatedTarget))) {
        window.setTimeout(function () {
          if (!help.matches(":hover, :focus-within")) help.classList.remove("context-help-dismissed");
        }, 0);
      }
    });
  });

  window.addEventListener("storage", function (event) {
    if (event.key !== key && event.key !== themeKey && event.key !== null) return;
    if (event.key === key || event.key === null) view = event.newValue === "legacy" ? "legacy" : "modern";
    if (event.key === themeKey) theme = event.newValue === "light" || event.newValue === "dark" ? event.newValue : (view === "legacy" ? "light" : "dark");
    if (event.key === null) theme = "dark";
    update();
    loadFirstLegacyRange();
  });

  window.addEventListener("resize", function () {
    const navigation = document.getElementById("target-navigation");
    if (navigation && window.matchMedia("(min-width: 901px)").matches) navigation.open = true;
  });
})();
