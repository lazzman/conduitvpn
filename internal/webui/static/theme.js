/* Shared three-way theme control for the login and management pages. */
"use strict";

(() => {
  const storageKey = "conduit-theme";
  const themes = ["system", "dark", "light"];
  const darkQuery = window.matchMedia("(prefers-color-scheme: dark)");
  let theme = localStorage.getItem(storageKey) || "system";
  if (!themes.includes(theme)) theme = "system";

  function effectiveTheme() {
    return theme === "system" ? (darkQuery.matches ? "dark" : "light") : theme;
  }

  function applyTheme() {
    const effective = effectiveTheme();
    document.documentElement.dataset.theme = effective;
    const colorScheme = document.querySelector('meta[name="color-scheme"]');
    if (colorScheme) colorScheme.content = theme === "system" ? "dark light" : effective;
  }

  function updateControl(control) {
    const button = control.querySelector("[data-theme-button]");
    if (!button) return;
    button.title = window.ConduitI18n.t(`theme.${theme}`);
    control.querySelectorAll("[data-theme-icon]").forEach((icon) => {
      icon.hidden = icon.dataset.themeIcon !== theme;
    });
    control.querySelectorAll(".theme-option").forEach((option) => {
      const selected = option.dataset.theme === theme;
      option.classList.toggle("active", selected);
      option.setAttribute("aria-checked", String(selected));
    });
  }

  function closeMenu(control, restoreFocus = false) {
    const button = control.querySelector("[data-theme-button]");
    const menu = control.querySelector("[data-theme-menu]");
    if (!button || !menu) return;
    const wasOpen = !menu.hidden;
    menu.hidden = true;
    button.setAttribute("aria-expanded", "false");
    if (restoreFocus && wasOpen) button.focus();
  }

  function openMenu(control) {
    const button = control.querySelector("[data-theme-button]");
    const menu = control.querySelector("[data-theme-menu]");
    if (!button || !menu) return;
    document.dispatchEvent(new CustomEvent("conduit-menu-open", { detail: { source: control } }));
    menu.hidden = false;
    button.setAttribute("aria-expanded", "true");
    const target = menu.querySelector('.theme-option[aria-checked="true"]') || menu.querySelector(".theme-option");
    if (target) target.focus();
  }

  function notifyThemeChange() {
    document.dispatchEvent(new Event("conduit-theme-change"));
  }

  function initControls() {
    document.querySelectorAll("[data-theme-control]").forEach((control) => {
      if (control.dataset.themeReady === "true") return;
      const button = control.querySelector("[data-theme-button]");
      const menu = control.querySelector("[data-theme-menu]");
      if (!button || !menu) return;

      control.dataset.themeReady = "true";
      updateControl(control);
      button.addEventListener("click", (event) => {
        event.stopPropagation();
        if (menu.hidden) openMenu(control);
        else closeMenu(control);
      });
      button.addEventListener("keydown", (event) => {
        if (event.key === "ArrowDown" || event.key === "ArrowUp") {
          event.preventDefault();
          openMenu(control);
        }
      });
      menu.addEventListener("click", (event) => {
        const option = event.target.closest(".theme-option");
        if (!option || !control.contains(option)) return;
        theme = option.dataset.theme;
        localStorage.setItem(storageKey, theme);
        applyTheme();
        document.querySelectorAll("[data-theme-control]").forEach(updateControl);
        closeMenu(control, true);
        notifyThemeChange();
      });
      menu.addEventListener("keydown", (event) => {
        const items = Array.from(menu.querySelectorAll(".theme-option"));
        const idx = items.indexOf(document.activeElement);
        if (event.key === "ArrowRight" || event.key === "ArrowDown") {
          event.preventDefault();
          items[(idx + 1 + items.length) % items.length]?.focus();
        } else if (event.key === "ArrowLeft" || event.key === "ArrowUp") {
          event.preventDefault();
          items[(idx - 1 + items.length) % items.length]?.focus();
        } else if (event.key === "Home") {
          event.preventDefault();
          items[0]?.focus();
        } else if (event.key === "End") {
          event.preventDefault();
          items[items.length - 1]?.focus();
        } else if (event.key === "Escape") {
          event.preventDefault();
          closeMenu(control, true);
        } else if (event.key === "Tab") {
          closeMenu(control, false);
        }
      });
      control.addEventListener("focusout", (event) => {
        if (!menu.hidden && !control.contains(event.relatedTarget)) {
          closeMenu(control, false);
        }
      });
      document.addEventListener("conduit-menu-open", (event) => {
        if (event.detail?.source !== control) closeMenu(control);
      });
      document.addEventListener("click", (event) => {
        if (!control.contains(event.target)) closeMenu(control);
      });
      document.addEventListener("keydown", (event) => {
        if (event.key === "Escape" && !menu.hidden) closeMenu(control, true);
      });
    });

    if (!window.__conduitThemeDarkWired) {
      window.__conduitThemeDarkWired = true;
      darkQuery.addEventListener("change", () => {
        if (theme !== "system") return;
        applyTheme();
        document.querySelectorAll("[data-theme-control]").forEach(updateControl);
        notifyThemeChange();
      });
    }
  }

  window.ConduitTheme = { initControls };
  applyTheme();
  document.addEventListener("conduit-language-change", () => {
    document.querySelectorAll("[data-theme-control]").forEach(updateControl);
  });
})();
