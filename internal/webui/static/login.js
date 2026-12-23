"use strict";

(() => {
  window.ConduitTheme.initControls();
  const form = document.getElementById("login_form");
  const btn = document.getElementById("submit_btn");
  const err = document.getElementById("login_err");
  const pwdInput = document.getElementById("login_password");
  const pwdToggle = document.getElementById("btn_toggle_pwd");
  const clearFieldError = () => {
    form.username.removeAttribute("aria-invalid");
    form.username.classList.remove("input-error");
    form.password.removeAttribute("aria-invalid");
    form.password.classList.remove("input-error");
  };
  form.username.addEventListener("input", clearFieldError);
  form.password.addEventListener("input", clearFieldError);
  if (pwdToggle && pwdInput) {
    pwdToggle.addEventListener("click", () => {
      const showing = pwdInput.type === "text";
      pwdInput.type = showing ? "password" : "text";
      pwdToggle.setAttribute("aria-pressed", String(!showing));
      pwdToggle.setAttribute("aria-label", window.ConduitI18n.t(showing ? "login.showPassword" : "login.hidePassword"));
      const openIcon = pwdToggle.querySelector(".eye-open");
      const closedIcon = pwdToggle.querySelector(".eye-closed");
      if (openIcon) openIcon.hidden = !showing;
      if (closedIcon) closedIcon.hidden = showing;
    });
  }
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    clearFieldError();
    btn.disabled = true;
    btn.setAttribute("aria-busy", "true");
    btn.textContent = window.ConduitI18n.t("login.submitting");
    err.hidden = true;
    try {
      const response = await fetch("./api/login", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ username: form.username.value, password: form.password.value }),
      });
      const data = await response.json().catch(() => ({}));
      if (data.ok) {
        location.href = "./";
        return;
      }
      err.textContent = window.ConduitI18n.errorMessage(data);
      err.hidden = false;
      form.username.setAttribute("aria-invalid", "true");
      form.username.classList.add("input-error");
      form.password.setAttribute("aria-invalid", "true");
      form.password.classList.add("input-error");
      form.password.focus();
    } catch (_) {
      err.textContent = window.ConduitI18n.t("errors.network");
      err.hidden = false;
    } finally {
      btn.disabled = false;
      btn.removeAttribute("aria-busy");
      btn.textContent = window.ConduitI18n.t("login.submit");
    }
  });
})();
