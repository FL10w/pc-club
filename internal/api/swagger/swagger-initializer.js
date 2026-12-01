function DemoScenarios({ React, getSystem }) {
  function mount(host) {
    if (!host || host.childElementCount) return;
    const { fn, specSelectors, layoutActions } = getSystem();
    host.append(document.querySelector("#demo-scenarios").content.cloneNode(true));

    for (const link of host.querySelectorAll("[data-operation]")) {
      const [verb, path] = link.textContent.trim().split(" ");
      const method = verb.toLowerCase();
      const badge = document.createElement("span");
      badge.className = "opblock-summary-method";
      badge.textContent = verb;
      const route = document.createElement("code");
      route.textContent = path;
      link.className = `demo-operation opblock opblock-${method}`;
      link.replaceChildren(badge, " ", route);

      const operation = specSelectors.specJson().getIn(["paths", path, method]);
      if (!operation) continue;
      const tag = operation.getIn(["tags", 0]) || "default";
      const id = fn.opId(operation.toJS(), path, method);
      link.href = `#/${encodeURIComponent(tag)}/${encodeURIComponent(id)}`;
      link.addEventListener("click", event => {
        if (event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
        event.preventDefault();
        if (window.location.hash !== link.hash) window.history.pushState(null, "", link.hash);
        layoutActions.updateFilter("");
        layoutActions.parseDeepLinkHash(decodeURIComponent(link.hash));
      });
    }

    const start = Date.now() + 60 * 60_000;
    for (const example of host.querySelectorAll("[data-booking-example]")) {
      example.textContent = JSON.stringify({
        user_id: null,
        place_id: null,
        starts_at: new Date(start).toISOString(),
        ends_at: new Date(start + 30 * 60_000).toISOString()
      }, null, 2);
    }

    for (const example of host.querySelectorAll("pre > code")) {
      const button = document.createElement("button");
      button.type = "button";
      button.className = "btn";
      button.textContent = "Копировать JSON";
      const status = document.createElement("span");
      status.setAttribute("role", "status");
      example.parentElement.after(button, status);
      button.addEventListener("click", async () => {
        try {
          await navigator.clipboard.writeText(example.textContent);
          status.textContent = "Скопировано";
        } catch {
          const selection = window.getSelection();
          const range = document.createRange();
          range.selectNodeContents(example);
          selection.removeAllRanges();
          selection.addRange(range);
          status.textContent = "JSON выделен. Нажмите Ctrl+C или ⌘C.";
        }
      });
    }
  }

  return {
    statePlugins: {
      layout: {
        wrapActions: {
          // The bundled parser treats underscores in generated IDs as spaces and may scroll before mount.
          parseDeepLinkHash: (original, { layoutActions }) => hash => {
            const target = /^#\/([\w-]+)\/([\w-]+)$/.exec(hash);
            if (!target) return original(hash);
            const [, tag, id] = target;
            layoutActions.show(["operations-tag", tag], true);
            layoutActions.show(["operations", tag, id], true);
            requestAnimationFrame(() => document.getElementById(`operations-${tag}-${id}`)?.scrollIntoView());
          }
        }
      }
    },
    wrapComponents: {
      InfoContainer: Original => props => React.createElement(React.Fragment, null,
        React.createElement(Original, props), React.createElement("div", { ref: mount }))
    }
  };
}

window.addEventListener("load", function () {
  window.ui = SwaggerUIBundle({
    url: "./openapi.json",
    dom_id: "#swagger-ui",
    presets: [SwaggerUIBundle.presets.apis],
    plugins: [DemoScenarios],
    layout: "BaseLayout",
    deepLinking: true,
    filter: true,
    displayRequestDuration: true,
    persistAuthorization: false,
    withCredentials: false,
    validatorUrl: null,
    supportedSubmitMethods: ["get", "post", "patch", "delete"]
  });
});
