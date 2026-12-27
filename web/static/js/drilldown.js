/* Category transaction drill-down modal controller.
 * Handles open/close, Escape key, backdrop click, body scroll lock, and focus
 * restoration. Contains no financial logic or calculations. */
(function () {
  var lastTrigger = null;

  function root() {
    return document.getElementById("drilldown-root");
  }

  function closeDrilldown() {
    var host = root();
    if (!host || !host.firstElementChild) return;
    host.innerHTML = "";
    document.body.classList.remove("has-drilldown-open");
    if (lastTrigger && typeof lastTrigger.focus === "function") {
      try { lastTrigger.focus(); } catch (_) {}
      lastTrigger = null;
    }
  }

  document.addEventListener("click", function (ev) {
    var trigger = ev.target.closest("[data-drilldown-trigger]");
    if (trigger) {
      lastTrigger = trigger;
      return;
    }
    if (ev.target.closest("[data-drilldown-close]")) {
      ev.preventDefault();
      closeDrilldown();
      return;
    }
    var backdrop = ev.target.closest("[data-drilldown-backdrop]");
    if (backdrop && ev.target === backdrop) {
      closeDrilldown();
    }
  });

  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape") {
      closeDrilldown();
    }
  });

  document.addEventListener("htmx:afterSwap", function (ev) {
    var host = root();
    if (!host || (ev.detail && ev.detail.target !== host)) return;
    var dialog = host.querySelector(".drilldown-dialog");
    if (dialog) {
      document.body.classList.add("has-drilldown-open");
      var closeBtn = host.querySelector("[data-drilldown-close]");
      if (closeBtn && typeof closeBtn.focus === "function") {
        closeBtn.focus();
      } else {
        dialog.focus();
      }
    } else {
      document.body.classList.remove("has-drilldown-open");
    }
  });
})();
