// frostroot gui: every screen, drawn from the server's API. Plain
// JavaScript, no framework, no build step, nothing from the network.
//
// Everything the API answers is untrusted: package names, paths, log lines
// and error text reach the page as text nodes and property values, never
// as markup. The screens follow docs/superpowers/mocks/gui; where the API
// gives less than a mock shows, the screen shows what the API gives.
(function () {
    "use strict";

    var screen = null;
    var where = null;

    // state is what the page knows of the server. The job and its events
    // come from /api/job on load and from /api/events as they happen.
    var state = {
        session: null,
        readiness: null,
        images: [],
        job: null,
        jobKey: "",
        jobSignature: "",
        events: [],
        lastEventId: 0,
        stream: null,
        view: null,
        notice: null,
        picking: false,
        renderCount: 0,
        stopped: false,
        detailsOpen: false
    };

    // The kinds of question this page can draw; any other lands in "More"
    // with its answer kept as it is.
    var drawnKinds = {"input": true, "select": true, "multi-select": true, "confirm": true, "note": true, "search": true};
    var foldMore = "More";
    var keyDistro = "distro";
    var keyTarget = "target";
    var keyCertificates = "certificates";
    var keyArchiveURL = "archive_url";

    // ---- Small helpers ----

    // el makes an element. Every value is set as a property or as text,
    // so nothing in it is ever read as markup.
    function el(tag, options, children) {
        var node = document.createElement(tag);
        var settings = options || {};
        Object.keys(settings).forEach(function (name) {
            var value = settings[name];
            if (name === "text") {
                node.textContent = value;
            } else if (name === "onClick") {
                node.addEventListener("click", value);
            } else {
                node[name] = value;
            }
        });
        (children || []).forEach(function (child) {
            if (child === null || child === undefined || child === false) {
                return;
            }
            node.appendChild(typeof child === "string" ? document.createTextNode(child) : child);
        });
        return node;
    }

    function clear(node) {
        while (node.firstChild) {
            node.removeChild(node.firstChild);
        }
    }

    function toArray(list) {
        return Array.prototype.slice.call(list);
    }

    function encode(value) {
        return encodeURIComponent(value || "");
    }

    // api asks the server. fetch in its default mode sends a POST's Origin,
    // which the server requires to be its own, whatever the referrer
    // policy.
    function api(method, path, body) {
        var init = {method: method, credentials: "same-origin", headers: {}};
        if (body !== undefined) {
            init.headers["Content-Type"] = "application/json";
            init.body = JSON.stringify(body);
        }
        return fetch(path, init).then(function (response) {
            return response.text().then(function (text) {
                var parsed = null;
                try {
                    parsed = text ? JSON.parse(text) : null;
                } catch (ignored) {
                    parsed = null;
                }
                return {status: response.status, ok: response.ok, body: parsed, text: text};
            });
        }, function (error) {
            return {status: 0, ok: false, body: {error: "frostroot does not answer: " + error.message}, text: ""};
        });
    }

    function errorOf(answer) {
        if (answer.body && answer.body.error) {
            return answer.body.error;
        }
        if (answer.status === 403) {
            return "This page's session has ended. Close it and start frostroot again.";
        }
        return "frostroot answered " + answer.status + ".";
    }

    function baseName(path) {
        var parts = String(path || "").split(/[\\/]/);
        return parts[parts.length - 1] || String(path || "");
    }

    function formatBytes(bytes) {
        var units = ["bytes", "KB", "MB", "GB", "TB"];
        var value = bytes;
        var unit = 0;
        while (value >= 1024 && unit < units.length - 1) {
            value /= 1024;
            unit += 1;
        }
        return (unit === 0 ? String(value) : value.toFixed(value < 10 ? 1 : 0)) + " " + units[unit];
    }

    function formatWhen(text) {
        var when = new Date(text);
        if (isNaN(when.getTime())) {
            return text;
        }
        return when.toLocaleString();
    }

    function familyName(distro) {
        if (distro === "ubuntu") {
            return "Ubuntu";
        }
        if (distro === "fedora") {
            return "Fedora";
        }
        return distro || "";
    }

    function describeImage(image) {
        return familyName(image.distro) + " " + (image.release || "") + (image.target === "disk" ? ", a disk image" : ", for WSL");
    }

    // shortLabel is an option's label before the description the form
    // puts after two spaces.
    function shortLabel(label) {
        var at = String(label).indexOf("  ");
        return at < 0 ? String(label) : String(label).slice(0, at);
    }

    function restOfLabel(label) {
        var at = String(label).indexOf("  ");
        return at < 0 ? "" : String(label).slice(at).trim();
    }

    // stripped is a line of frostroot's without its "frostroot: " and its
    // line break.
    function stripped(text) {
        return String(text || "").replace(/\s+$/, "").replace(/^frostroot( [a-z]+)*: /, "");
    }

    function splitNames(text) {
        return String(text || "").split(/[\s,]+/).filter(function (name) {
            return name !== "";
        });
    }

    // ---- Pieces of a screen ----

    // setWhere shows where the screen is, each step back a link, and names
    // the screen in the title, which a window shows in its title bar and
    // the task bar.
    function setWhere(parts) {
        clear(where);
        parts.forEach(function (part, index) {
            if (index > 0) {
                where.appendChild(document.createTextNode(" › "));
            }
            where.appendChild(part.href ? el("a", {href: part.href, text: part.text}) : document.createTextNode(part.text));
        });
        setTitle(parts.length > 0 ? parts[parts.length - 1].text : "");
    }

    // setTitle names the program and the screen: "frostroot" alone at home.
    function setTitle(screenName) {
        document.title = screenName ? screenName + " – frostroot" : "frostroot";
    }

    function imagesCrumb() {
        return {text: "Images", href: "#/"};
    }

    function imageCrumb(dir) {
        return {text: imageName(dir), href: "#/image?dir=" + encode(dir)};
    }

    function banner(kind, strong, text) {
        return el("div", {className: "banner " + kind}, [strong ? el("strong", {text: strong}) : null, text || null]);
    }

    function button(label, options) {
        var settings = options || {};
        var classes = "button" + (settings.primary ? " primary" : "") + (settings.big ? " big" : "") + (settings.danger ? " danger" : "");
        if (settings.href) {
            return el("a", {className: classes, href: settings.href, text: label});
        }
        var made = el("button", {className: classes, type: "button", text: label, disabled: !!settings.disabled});
        if (settings.onClick) {
            made.addEventListener("click", function (event) {
                event.preventDefault();
                settings.onClick(event);
            });
        }
        return made;
    }

    function actions(buttons) {
        return el("div", {className: "actions"}, buttons);
    }

    function fold(summary, value, children, open) {
        var details = el("details", {className: "fold", open: !!open}, [
            el("summary", {}, [summary, value ? el("span", {className: "summary-value", text: value}) : null])
        ]);
        children.forEach(function (child) {
            if (child) {
                details.appendChild(child);
            }
        });
        return details;
    }

    function logBlock(text) {
        return el("pre", {className: "log", text: text});
    }

    // whatFrostrootSaid folds frostroot's own words under the screen that
    // rewords them.
    function whatFrostrootSaid(failure, open) {
        var words = failure.message || "";
        if (failure.explanation) {
            words += "\n" + failure.explanation;
        }
        return fold("What frostroot said", "", [logBlock(words)], open);
    }

    function paragraph(text, className) {
        return el("p", {className: className || "", text: text});
    }

    function showNotice(screenNode) {
        if (state.notice) {
            screenNode.appendChild(banner(state.notice.kind, state.notice.strong, state.notice.text));
            state.notice = null;
        }
    }

    function setNotice(kind, strong, text) {
        state.notice = {kind: kind, strong: strong, text: text};
    }

    // newRender starts drawing a screen and returns a test of whether it
    // is still the screen to draw once an answer comes back.
    function newRender() {
        state.renderCount += 1;
        state.view = null;
        state.picking = false;
        var mine = state.renderCount;
        return function () {
            return mine === state.renderCount && !state.picking;
        };
    }

    function showError(text) {
        clear(screen);
        screen.appendChild(banner("bad", "frostroot could not do that.", text));
        screen.appendChild(actions([button("Back to images", {href: "#/"})]));
    }

    // ---- What the page knows of the server ----

    function loadSession() {
        if (state.session) {
            return Promise.resolve(state.session);
        }
        return api("GET", "/api/session").then(function (answer) {
            state.session = answer.ok ? answer.body : {showFolders: false, version: ""};
            return state.session;
        });
    }

    function loadReadiness() {
        return api("GET", "/api/readiness").then(function (answer) {
            if (answer.ok) {
                state.readiness = answer.body;
            }
            return state.readiness;
        });
    }

    function loadImages() {
        return api("GET", "/api/images").then(function (answer) {
            if (answer.ok && Array.isArray(answer.body)) {
                state.images = answer.body;
            }
            return state.images;
        });
    }

    function imageOf(dir) {
        for (var i = 0; i < state.images.length; i += 1) {
            if (state.images[i].dir === dir) {
                return state.images[i];
            }
        }
        return null;
    }

    function imageName(dir) {
        var image = imageOf(dir);
        return image && image.name ? image.name : baseName(dir);
    }

    function onWindows() {
        return !!(state.readiness && state.readiness.inGuest);
    }

    function canShowFolders() {
        return !!(state.session && state.session.showFolders);
    }

    function showInFolder(dir, file) {
        var body = {dir: dir};
        if (file) {
            body.file = file;
        }
        api("POST", "/api/show", body).then(function (answer) {
            if (!answer.ok) {
                window.alert(errorOf(answer));
            }
        });
    }

    function jobRunning() {
        return !!(state.job && (state.job.state === "running" || state.job.state === "stopping"));
    }

    function jobKeyOf(job) {
        return job ? job.name + "|" + job.started : "";
    }

    var jobNouns = {
        "build": "A build",
        "offline-build": "An offline rebuild",
        "vendor": "Making an image rebuildable offline",
        "guest-fetch": "Getting the guest image",
        "import": "An import into WSL"
    };

    function jobSentence(job) {
        var noun = jobNouns[job.name] || job.name;
        if (job.dir) {
            noun += " (" + imageName(job.dir) + ")";
        }
        return noun;
    }

    // ---- Jobs ----

    function askToNotify() {
        if ("Notification" in window && window.Notification.permission === "default") {
            try {
                window.Notification.requestPermission();
            } catch (ignored) {
                // An older browser asks with a callback; the job runs either way.
            }
        }
    }

    function notifyEnded(job) {
        if (!("Notification" in window) || window.Notification.permission !== "granted" || !document.hidden) {
            return;
        }
        var ended = job.state === "succeeded" ? " is done." : " ended without finishing.";
        try {
            var shown = new window.Notification("frostroot", {body: jobSentence(job) + ended});
            shown.addEventListener("click", function () {
                window.focus();
                window.location.hash = "#/job";
            });
        } catch (ignored) {
            // A browser that cannot notify: the page says it when it is looked at.
        }
    }

    // startJob asks for a job and shows it, or says which job keeps it
    // from starting.
    function startJob(path, body) {
        askToNotify();
        return api("POST", path, body).then(function (answer) {
            if (answer.status === 202 && answer.body) {
                adoptJob(answer.body);
                if (window.location.hash === "#/job") {
                    render();
                } else {
                    window.location.hash = "#/job";
                }
                return true;
            }
            if (answer.status === 409) {
                setNotice("warn", "One thing at a time.", errorOf(answer) + ". It is shown under Images.");
            } else {
                setNotice("bad", "That did not start.", errorOf(answer));
            }
            render();
            return false;
        });
    }

    function adoptJob(job) {
        var key = jobKeyOf(job);
        if (key !== state.jobKey) {
            state.jobKey = key;
            state.events = [];
        }
        state.job = job;
        state.jobSignature = jobKeyOf(job) + "|" + job.state + "|" + job.cancellable;
    }

    function connectEvents() {
        if (!("EventSource" in window)) {
            return;
        }
        var source = new window.EventSource("/api/events");
        source.addEventListener("message", function (message) {
            var event;
            try {
                event = JSON.parse(message.data);
            } catch (ignored) {
                return;
            }
            receive(event);
        });
        state.stream = source;
    }

    function receive(event) {
        if (event.id) {
            if (event.id <= state.lastEventId) {
                return;
            }
            state.lastEventId = event.id;
        }
        if (event.kind === "job") {
            var before = state.job;
            var job = event.job || null;
            if (job === null) {
                return;
            }
            var signature = jobKeyOf(job) + "|" + job.state + "|" + job.cancellable;
            var changed = signature !== state.jobSignature;
            adoptJob(job);
            if (changed) {
                jobChanged(before, job);
            }
            return;
        }
        if (!state.jobKey) {
            return;
        }
        state.events.push(event);
        if (state.view) {
            applyEvent(state.view, event);
        }
    }

    function jobChanged(before, job) {
        var wasRunning = before && jobKeyOf(before) === jobKeyOf(job) && (before.state === "running" || before.state === "stopping");
        if (wasRunning && (job.state === "succeeded" || job.state === "failed")) {
            notifyEnded(job);
        }
        if (state.picking) {
            return;
        }
        var route = parseRoute().name;
        if (route === "job" || route === "" || route === "image") {
            render();
        }
    }

    // ---- Routing ----

    function parseRoute() {
        var hash = window.location.hash.replace(/^#\/?/, "");
        var at = hash.indexOf("?");
        var name = at < 0 ? hash : hash.slice(0, at);
        var query = at < 0 ? "" : hash.slice(at + 1);
        return {name: name, params: new URLSearchParams(query)};
    }

    var screens = {};

    function render() {
        if (state.stopped) {
            return;
        }
        var route = parseRoute();
        var draw = screens[route.name] || screens[""];
        draw(route.params);
    }

    // ---- Home ----

    var setupTitles = {
        "no-qemu": "QEMU",
        "qemu-version": "QEMU",
        "no-guest": "The guest image",
        "no-linux-binary": "frostroot for Linux",
        "no-room": "Free disk",
        "no-mmdebstrap": "mmdebstrap and Ubuntu's signing keys",
        "no-keyring": "Ubuntu's signing keys",
        "not-linux": "A system frostroot builds on",
        "wsl1": "WSL 2",
        "user-namespaces-restricted": "Building as yourself",
        "no-user-namespaces": "Building as yourself"
    };

    function setupBlock(readiness) {
        var missing = readiness.missing;
        var fixes = [];
        if (missing.kind === "no-guest") {
            fixes.push(button("Get the guest image", {primary: true, href: "#/guest"}));
        } else {
            fixes.push(button("Check again", {primary: true, onClick: render}));
        }
        var block = el("div", {}, [
            el("h1", {text: "Get ready to build"}),
            paragraph(readiness.inGuest ?
                "Windows can't make a Linux image by itself, so frostroot builds it inside a small Linux machine on this PC. Nothing here needs an administrator." :
                "frostroot builds on this computer, and it needs something it does not have yet.", "lead"),
            el("ul", {className: "checklist"}, [
                el("li", {}, [
                    el("span", {className: "mark bad"}),
                    el("div", {className: "body"}, [
                        el("div", {className: "title", text: setupTitles[missing.kind] || "This computer"}),
                        el("div", {className: "detail", text: stripped(missing.message)})
                    ]),
                    el("div", {className: "side"}, fixes)
                ])
            ]),
            paragraph("frostroot checks one thing at a time, as a build does: once this is in place, it says whether anything else is missing. You can answer the questions for an image now and build it later.", "small muted")
        ]);
        if (missing.kind === "no-mmdebstrap" || missing.kind === "no-keyring") {
            block.appendChild(fold("Install it yourself", "", [
                paragraph("In a terminal:", "small"),
                logBlock("sudo apt install mmdebstrap ubuntu-keyring")
            ]));
        }
        return block;
    }

    function jobBanner() {
        var job = state.job;
        if (!job) {
            return null;
        }
        var link = el("a", {href: "#/job", text: "Show it"});
        if (jobRunning()) {
            return el("div", {className: "banner info"}, [el("strong", {text: jobSentence(job) + " is running."}), link]);
        }
        var outcome = job.outcome || {};
        if (outcome.result) {
            return el("div", {className: "banner ok"}, [el("strong", {text: jobSentence(job) + " finished " + formatWhen(job.ended) + "."}), link]);
        }
        var failure = outcome.failure || {};
        var said = failure.kind === "interrupted" ? " was stopped " : " did not finish ";
        return el("div", {className: "banner " + (failure.kind === "interrupted" ? "warn" : "bad")}, [el("strong", {text: jobSentence(job) + said + formatWhen(job.ended) + "."}), link]);
    }

    function imageRow(image) {
        var tag;
        var detail;
        if (image.problem) {
            tag = el("span", {className: "tag warn", text: "cannot be read"});
            detail = image.problem;
        } else {
            detail = describeImage(image) + " · " + (image.built ? "built " + formatWhen(image.lockedAt) : "not built yet");
            if (image.changed) {
                tag = el("span", {className: "tag warn", text: "changed since built"});
            } else if (image.vendored) {
                tag = el("span", {className: "tag ok", text: "rebuildable offline"});
            } else if (image.built) {
                tag = el("span", {className: "tag", text: "built"});
            } else {
                tag = el("span", {className: "tag", text: "not built"});
            }
        }
        return el("li", {}, [
            el("a", {href: "#/image?dir=" + encode(image.dir)}, [
                el("div", {className: "body"}, [
                    el("div", {className: "title", text: image.name || baseName(image.dir)}),
                    el("div", {className: "detail", text: detail})
                ]),
                tag
            ])
        ]);
    }

    function openFolder() {
        pick({title: "Open an image folder", lead: "Choose a folder that holds a frostroot.toml: one made with frostroot init, or one a colleague shared.", folder: true}).then(function (dir) {
            if (!dir) {
                return;
            }
            api("POST", "/api/images/open", {dir: dir}).then(function (answer) {
                if (!answer.ok) {
                    setNotice("bad", "That folder holds no image.", errorOf(answer));
                    render();
                    return;
                }
                loadImages().then(function () {
                    window.location.hash = "#/image?dir=" + encode(dir);
                });
            });
        });
    }

    screens[""] = function () {
        var current = newRender();
        setWhere([]);
        Promise.all([loadSession(), loadReadiness(), loadImages()]).then(function () {
            if (!current()) {
                return;
            }
            clear(screen);
            showNotice(screen);
            var running = jobBanner();
            if (running) {
                screen.appendChild(running);
            }
            var ready = !state.readiness || state.readiness.ready || !state.readiness.missing;
            if (!ready) {
                screen.appendChild(setupBlock(state.readiness));
            }
            screen.appendChild(el("h1", {text: "Your images"}));
            screen.appendChild(paragraph("An image is a Linux system you describe once and can build again, the same, whenever you need it.", "lead"));
            screen.appendChild(actions([
                button("New image", {primary: ready, big: ready, href: "#/new"}),
                button("Open an image folder…", {onClick: openFolder})
            ]));
            if (state.images.length === 0) {
                screen.appendChild(paragraph("No images yet. Your first takes a name, a few ticks and one button.", "muted"));
                return;
            }
            var list = el("ul", {className: "imagelist"});
            state.images.forEach(function (image) {
                list.appendChild(imageRow(image));
            });
            screen.appendChild(list);
        });
    };

    // ---- The folder and file picker ----

    // pick shows the server's picker in place of the screen and resolves
    // with the path chosen, or "" when the person goes back. A browser
    // gives a page a file's contents and not its path, so the server lists
    // its own folders.
    function pick(options) {
        return new Promise(function (resolve) {
            var saved = toArray(screen.childNodes);
            var savedWhere = toArray(where.childNodes);
            saved.forEach(function (node) {
                screen.removeChild(node);
            });
            state.picking = true;
            var mine = state.renderCount;
            var body = el("div");
            function finish(path) {
                if (mine !== state.renderCount) {
                    return;
                }
                state.picking = false;
                clear(screen);
                saved.forEach(function (node) {
                    screen.appendChild(node);
                });
                clear(where);
                savedWhere.forEach(function (node) {
                    where.appendChild(node);
                });
                resolve(path);
            }
            screen.appendChild(el("h1", {text: options.title}));
            if (options.lead) {
                screen.appendChild(paragraph(options.lead, "lead"));
            }
            screen.appendChild(body);
            screen.appendChild(actions([button("Back", {onClick: function () {
                finish("");
            }})]));
            function show(dir) {
                api("GET", "/api/browse?dir=" + encode(dir) + "&files=" + encode(options.files || "")).then(function (answer) {
                    if (mine !== state.renderCount || !state.picking) {
                        return;
                    }
                    clear(body);
                    var listing = answer.body || {};
                    if (!answer.ok) {
                        body.appendChild(banner("bad", "That folder cannot be listed.", errorOf(answer)));
                    }
                    var roots = el("div", {className: "picker-roots"});
                    (listing.roots || []).forEach(function (root) {
                        roots.appendChild(button(root, {onClick: function () {
                            show(root);
                        }}));
                    });
                    body.appendChild(roots);
                    if (!listing.dir) {
                        if (answer.ok) {
                            body.appendChild(paragraph("Start from your own folder or a drive.", "small muted"));
                        }
                        return;
                    }
                    body.appendChild(el("p", {className: "picker-where small"}, ["In ", el("span", {className: "mono", text: listing.dir})]));
                    var list = el("ul", {className: "entries"});
                    if (listing.parent) {
                        list.appendChild(el("li", {}, [el("button", {type: "button", onClick: function () {
                            show(listing.parent);
                        }}, [el("span", {className: "kind", text: "up"}), ".."])]));
                    }
                    (listing.entries || []).forEach(function (entry) {
                        list.appendChild(el("li", {}, [el("button", {type: "button", onClick: function () {
                            if (entry.folder) {
                                show(entry.path);
                            } else {
                                finish(entry.path);
                            }
                        }}, [el("span", {className: "kind", text: entry.folder ? "folder" : "file"}), entry.name])]));
                    });
                    body.appendChild(list);
                    if ((listing.entries || []).length === 0) {
                        body.appendChild(paragraph(options.folder ? "No folders in here." : "Nothing in here to choose.", "small muted"));
                    }
                    if (options.folder) {
                        body.appendChild(actions([button("Use this folder", {primary: true, onClick: function () {
                            finish(listing.dir);
                        }})]));
                    }
                });
            }
            show(options.start || "");
        });
    }

    // ---- The questions ----

    function askedFor(field, values) {
        var family = values[keyDistro] || "ubuntu";
        var target = values[keyTarget] || "wsl";
        var families = field.families || [];
        var targets = field.targets || [];
        return (families.length === 0 || families.indexOf(family) >= 0) && (targets.length === 0 || targets.indexOf(target) >= 0);
    }

    function optionValues(field) {
        return (field.options || []).map(function (option) {
            return option.value;
        });
    }

    function answerSummary(field, value) {
        if (field.kind === "select") {
            var found = (field.options || []).filter(function (option) {
                return option.value === value;
            })[0];
            return found ? shortLabel(found.label) : (value || "");
        }
        if (field.kind === "confirm") {
            return value === true ? field.title : "";
        }
        if (field.kind === "multi-select") {
            var list = Array.isArray(value) ? value : [];
            return list.length > 3 ? list.length + " chosen" : list.join(", ");
        }
        if (typeof value === "string") {
            return value.trim();
        }
        return "";
    }

    function scheduleCheck(model) {
        if (model.checkTimer) {
            window.clearTimeout(model.checkTimer);
        }
        model.checkTimer = window.setTimeout(function () {
            checkAnswers(model);
        }, 450);
    }

    function changed(model, key, value) {
        model.values[key] = value;
        if (key === keyDistro || key === keyTarget) {
            drawFields(model);
        } else {
            updateSummaries(model);
        }
        scheduleCheck(model);
    }

    function fieldId(model, field) {
        model.idCount += 1;
        return "field-" + field.key + "-" + model.idCount;
    }

    function help(text) {
        return text ? el("span", {className: "help", text: text}) : null;
    }

    function drawInput(model, field) {
        var id = fieldId(model, field);
        var input = el("input", {type: "text", id: id, value: model.values[field.key] || "", placeholder: field.placeholder || ""});
        input.addEventListener("input", function () {
            changed(model, field.key, input.value);
        });
        var box = el("div", {className: "field"}, [el("label", {htmlFor: id, text: field.title}), help(field.description), input]);
        if (field.key === keyCertificates) {
            box.appendChild(certificateButton(model, input));
        }
        return box;
    }

    // certificateButton copies a certificate file into the image's folder
    // and names it in the answer: the recipe takes only files beside it.
    function certificateButton(model, input) {
        if (!model.dir) {
            return paragraph("To add a certificate file, save the image first, then use Change: the file is copied into the image's folder.", "small muted");
        }
        var status = el("span", {className: "small muted"});
        var add = button("Add a certificate file…", {onClick: function () {
            pick({title: "Choose the certificate file", lead: "Your IT department has it: the root certificate of the network's proxy, as a .pem, .crt or .cer file. It is copied into the image's folder.", files: ".pem,.crt,.cer,.der"}).then(function (file) {
                if (!file) {
                    return;
                }
                api("POST", "/api/certificates/add", {dir: model.dir, file: file}).then(function (answer) {
                    if (!answer.ok) {
                        status.textContent = " " + errorOf(answer);
                        return;
                    }
                    var names = splitNames(input.value);
                    if (names.indexOf(answer.body.path) < 0) {
                        names.push(answer.body.path);
                    }
                    input.value = names.join(" ");
                    status.textContent = " Copied as " + answer.body.path + ".";
                    changed(model, keyCertificates, input.value);
                });
            });
        }});
        return el("div", {className: "actions"}, [add, status]);
    }

    function drawSelect(model, field) {
        var id = fieldId(model, field);
        var options = field.options || [];
        if (options.length > 0 && options.length <= 3 && !field.filterable) {
            var choices = el("div", {className: "choices"});
            options.forEach(function (option) {
                var radio = el("input", {type: "radio", name: id, value: option.value, checked: model.values[field.key] === option.value});
                radio.addEventListener("change", function () {
                    if (radio.checked) {
                        changed(model, field.key, option.value);
                    }
                });
                choices.appendChild(el("label", {className: "choice"}, [radio, el("span", {}, [shortLabel(option.label), help(option.description || restOfLabel(option.label))])]));
            });
            return el("div", {className: "field"}, [el("span", {className: "label", text: field.title}), help(field.description), choices]);
        }
        var select = el("select", {id: id});
        options.forEach(function (option) {
            var text = shortLabel(option.label) + (option.description ? ": " + option.description : "");
            select.appendChild(el("option", {value: option.value, text: text, selected: model.values[field.key] === option.value}));
        });
        select.addEventListener("change", function () {
            changed(model, field.key, select.value);
        });
        return el("div", {className: "field"}, [el("label", {htmlFor: id, text: field.title}), help(field.description), select]);
    }

    function drawMultiSelect(model, field) {
        var chosen = Array.isArray(model.values[field.key]) ? model.values[field.key].slice() : [];
        model.values[field.key] = chosen;
        var box = el("div", {className: "field"}, [el("span", {className: "label", text: field.title})]);
        var groups = el("div");
        var pills = [];
        var group = null;
        var groupName = null;
        (field.options || []).forEach(function (option) {
            var category = option.description || "";
            if (group === null || category !== groupName) {
                groupName = category;
                if (category) {
                    groups.appendChild(el("div", {className: "group-title", text: category}));
                }
                group = el("div", {className: "pills"});
                groups.appendChild(group);
            }
            var box2 = el("input", {type: "checkbox", checked: chosen.indexOf(option.value) >= 0});
            box2.addEventListener("change", function () {
                var list = model.values[field.key].filter(function (name) {
                    return name !== option.value;
                });
                if (box2.checked) {
                    list.push(option.value);
                }
                changed(model, field.key, list);
            });
            var described = restOfLabel(option.label);
            var pill = el("label", {className: "pill"}, [box2, el("span", {}, [shortLabel(option.label), described ? el("small", {text: described}) : null])]);
            pill.searchText = (option.value + " " + option.label).toLowerCase();
            pills.push(pill);
            group.appendChild(pill);
        });
        if (field.filterable) {
            var filter = el("input", {type: "search", placeholder: "Type to narrow the list"});
            filter.addEventListener("input", function () {
                var wanted = filter.value.trim().toLowerCase();
                pills.forEach(function (pill) {
                    pill.classList.toggle("hidden", wanted !== "" && pill.searchText.indexOf(wanted) < 0);
                });
            });
            box.appendChild(filter);
        }
        box.appendChild(groups);
        return box;
    }

    function drawConfirm(model, field) {
        var box = el("input", {type: "checkbox", checked: model.values[field.key] === true});
        box.addEventListener("change", function () {
            changed(model, field.key, box.checked);
        });
        return el("label", {className: "toggle"}, [box, el("span", {}, [el("span", {className: "label", text: field.title}), help(field.description)])]);
    }

    function drawNote(field) {
        return el("div", {className: "field"}, [el("span", {className: "label", text: field.title}), paragraph(field.description || "", "small")]);
    }

    // drawSearch is a list of names, found in the index the server opens or
    // typed: Enter adds what was typed, a click adds what was found.
    function drawSearch(model, field) {
        var id = fieldId(model, field);
        var input = el("input", {type: "search", id: id, placeholder: field.placeholder || "", autocomplete: "off"});
        var chips = el("div", {className: "chips"});
        var results = el("ul", {className: "results hidden"});
        var about = el("p", {className: "small muted hidden"});
        var timer = null;
        var asked = 0;
        function names() {
            return splitNames(model.values[field.key]);
        }
        function drawChips() {
            clear(chips);
            names().forEach(function (name) {
                chips.appendChild(el("button", {type: "button", className: "chip", title: "Remove " + name, text: name + " ×", onClick: function () {
                    changed(model, field.key, names().filter(function (other) {
                        return other !== name;
                    }).join(" "));
                    drawChips();
                }}));
            });
        }
        function add(list) {
            var current = names();
            list.forEach(function (name) {
                if (current.indexOf(name) < 0) {
                    current.push(name);
                }
            });
            changed(model, field.key, current.join(" "));
            drawChips();
        }
        function search() {
            var query = input.value.trim();
            if (query.length < 2) {
                results.classList.add("hidden");
                return;
            }
            asked += 1;
            var mine = asked;
            api("POST", "/api/search", {dir: model.dir, answers: answersOf(model), field: field.key, query: query, limit: 20}).then(function (answer) {
                if (mine !== asked) {
                    return;
                }
                clear(results);
                about.classList.remove("hidden");
                if (!answer.ok) {
                    results.classList.add("hidden");
                    about.textContent = "No index to search (" + errorOf(answer) + "). Type a name and press Enter to add it.";
                    return;
                }
                var found = answer.body;
                about.textContent = "Searched " + (found.index || "the index") + ": " + found.total + " found." + ((found.unread || []).length ? " Not read: " + found.unread.join(", ") + "." : "");
                (found.matches || []).forEach(function (match) {
                    // A row says everything the index said of the package:
                    // the recipe source it comes from, its component and
                    // its section, then what it is.
                    var said = [match.origin, match.component, match.section, match.description].filter(Boolean).join(" · ");
                    results.appendChild(el("li", {}, [el("button", {type: "button", onClick: function () {
                        add([match.name]);
                        input.value = "";
                        results.classList.add("hidden");
                    }}, [match.name + (match.version ? " " + match.version : ""), said ? el("small", {text: said}) : null])]));
                });
                results.classList.toggle("hidden", (found.matches || []).length === 0);
            });
        }
        input.addEventListener("keydown", function (event) {
            if (event.key !== "Enter") {
                return;
            }
            event.preventDefault();
            add(splitNames(input.value));
            input.value = "";
            results.classList.add("hidden");
        });
        input.addEventListener("input", function () {
            if (timer) {
                window.clearTimeout(timer);
            }
            timer = window.setTimeout(search, 300);
        });
        drawChips();
        return el("div", {className: "field"}, [el("label", {htmlFor: id, text: field.title}), help(field.description), input, results, about, chips]);
    }

    // drawUnknown keeps a question this page cannot draw in sight, with
    // its answer, so that a new recipe field is never dropped unseen.
    function drawUnknown(model, field) {
        var value = model.values[field.key];
        return el("div", {className: "field"}, [
            el("span", {className: "label", text: field.title}),
            help(field.description),
            paragraph("This page cannot ask this question yet (" + field.kind + "); its answer stays " + JSON.stringify(value === undefined ? null : value) + ". frostroot edit asks it in a terminal.", "small muted")
        ]);
    }

    function drawField(model, field) {
        switch (field.kind) {
        case "input":
            return drawInput(model, field);
        case "select":
            return drawSelect(model, field);
        case "multi-select":
            return drawMultiSelect(model, field);
        case "confirm":
            return drawConfirm(model, field);
        case "note":
            return drawNote(field);
        case "search":
            return drawSearch(model, field);
        default:
            return drawUnknown(model, field);
        }
    }

    // mirrorField is the mirror the recipe names, which no question asks:
    // an edit shows it so that it can be changed, as edit --mirror does.
    function mirrorField(model) {
        var id = "field-mirror";
        var input = el("input", {type: "text", id: id, value: model.values[keyArchiveURL] || ""});
        input.addEventListener("input", function () {
            changed(model, keyArchiveURL, input.value.trim());
        });
        return el("div", {className: "field"}, [
            el("label", {htmlFor: id, text: "This network's own mirror of Ubuntu"}),
            help("Leave it empty to use Ubuntu's archive. The mirror is yours to trust: no signature on it is checked, in the build or in the image."),
            input
        ]);
    }

    // drawFields lays the questions out as the server places them: the
    // shown ones grouped by page, the rest folded, each fold with a summary
    // of its answers.
    function drawFields(model) {
        var openFolds = {};
        toArray(model.container.querySelectorAll("details.fold")).forEach(function (details) {
            openFolds[details.foldName] = details.open;
        });
        clear(model.container);
        model.idCount = 0;
        model.summaries = [];
        var values = model.values;
        var asked = model.fields.filter(function (field) {
            return askedFor(field, values);
        });
        asked.forEach(function (field) {
            var options = optionValues(field);
            if (field.kind === "select" && options.length > 0 && options.indexOf(values[field.key]) < 0) {
                // A switch of family: the release list is the new family's,
                // oldest first, so its newest is the last.
                values[field.key] = options[options.length - 1];
            }
        });
        var byFold = {};
        asked.forEach(function (field) {
            var placed = drawnKinds[field.kind] && model.folds.indexOf(field.fold) >= 0 ? field.fold : foldMore;
            (byFold[placed] = byFold[placed] || []).push(field);
        });
        var showMirror = model.editing && keyArchiveURL in values && (values[keyDistro] || "ubuntu") === "ubuntu" && (values[keyTarget] || "wsl") === "wsl";
        model.folds.forEach(function (foldName) {
            var fields = byFold[foldName] || [];
            var extra = foldName === "Network" && showMirror ? [mirrorField(model)] : [];
            if (fields.length === 0 && extra.length === 0) {
                return;
            }
            if (foldName === "") {
                var section = null;
                var page = null;
                fields.forEach(function (field) {
                    if (section === null || field.page !== page) {
                        page = field.page;
                        section = el("div", {className: "section"}, [el("h2", {text: page})]);
                        model.container.appendChild(section);
                    }
                    section.appendChild(drawField(model, field));
                });
                return;
            }
            var value = el("span", {className: "summary-value"});
            var details = el("details", {className: "fold", open: !!openFolds[foldName]}, [el("summary", {}, [foldName, value])]);
            details.foldName = foldName;
            fields.forEach(function (field) {
                details.appendChild(drawField(model, field));
            });
            extra.forEach(function (node) {
                details.appendChild(node);
            });
            model.summaries.push({node: value, fields: fields, mirror: extra.length > 0});
            model.container.appendChild(details);
        });
        updateSummaries(model);
    }

    function updateSummaries(model) {
        model.summaries.forEach(function (summary) {
            var parts = summary.fields.map(function (field) {
                return answerSummary(field, model.values[field.key]);
            });
            if (summary.mirror && model.values[keyArchiveURL]) {
                parts.push("mirror " + model.values[keyArchiveURL]);
            }
            summary.node.textContent = parts.filter(function (part) {
                return part !== "";
            }).join(" · ") || "none";
        });
    }

    function answersOf(model) {
        var answers = {};
        Object.keys(model.values).forEach(function (key) {
            answers[key] = model.values[key];
        });
        return answers;
    }

    function checkAnswers(model) {
        model.checkTimer = null;
        api("POST", "/api/form/check", {dir: model.dir, answers: answersOf(model)}).then(function (answer) {
            if (!document.body.contains(model.problems)) {
                return;
            }
            clear(model.problems);
            clear(model.preview);
            if (!answer.ok) {
                model.problems.appendChild(banner("bad", "These answers cannot be checked.", errorOf(answer)));
                return;
            }
            var check = answer.body;
            if (check.problems.length > 0) {
                var list = el("ul", {className: "problems"});
                check.problems.forEach(function (problem) {
                    list.appendChild(el("li", {text: problem}));
                });
                model.problems.appendChild(el("div", {className: "banner bad"}, [el("strong", {text: "Before it can be saved:"}), list]));
            }
            if (check.warning) {
                model.problems.appendChild(banner("warn", "", check.warning));
            }
            model.unchanged = check.unchanged;
            if (check.text) {
                model.preview.appendChild(fold(check.heading || "What frostroot.toml will say", "", [logBlock(check.text)]));
            }
        });
    }

    function writtenProblems(written) {
        return (written && written.problems || []).join("\n");
    }

    // joinPath names a folder inside dir, with dir's own separator.
    function joinPath(dir, name) {
        var separator = String(dir).indexOf("\\") >= 0 ? "\\" : "/";
        return String(dir).replace(/[\\/]+$/, "") + separator + name;
    }

    function checkFolder(dir) {
        return api("GET", "/api/images/folder?dir=" + encode(dir)).then(function (answer) {
            return answer.ok ? answer.body : {folder: dir, usable: false, problem: errorOf(answer)};
        });
    }

    // folderChoice is where a new image is kept: a folder of its own under
    // frostroot's, unless the person chooses one. A folder chosen must be
    // new or empty; one that holds an image already is opened instead.
    function folderChoice(model) {
        var shown = el("span", {className: "small"});
        var status = el("div");
        function showChoice() {
            shown.textContent = model.folder || "A new folder named after the image, in frostroot's own folder";
        }
        function useFolder(dir) {
            model.folder = dir;
            clear(status);
            showChoice();
        }
        function offerOpen(check) {
            status.appendChild(el("div", {className: "banner warn"}, [
                el("strong", {text: "That folder already has an image."}),
                stripped(check.problem),
                actions([
                    button("Open it", {onClick: function () {
                        api("POST", "/api/images/open", {dir: check.folder}).then(function (answer) {
                            if (!answer.ok) {
                                clear(status);
                                status.appendChild(banner("bad", "That folder cannot be opened.", errorOf(answer)));
                                return;
                            }
                            loadImages().then(function () {
                                window.location.hash = "#/image?dir=" + encode(check.folder);
                            });
                        });
                    }}),
                    button("Choose another folder", {onClick: choose})
                ])
            ]));
        }
        function choose() {
            pick({title: "Where should the image live?", lead: "An image is a folder: its description, the list of exact versions, and the built file. Choose an empty folder, or one to make a new folder in. Keep it somewhere you back up, or in a git repository to share it.", folder: true}).then(function (dir) {
                if (!dir) {
                    return;
                }
                clear(status);
                checkFolder(dir).then(function (check) {
                    if (check.usable) {
                        useFolder(check.folder);
                        return;
                    }
                    if (check.hasImage) {
                        offerOpen(check);
                        return;
                    }
                    var name = String(model.values.image_name || "").trim();
                    var inside = name ? joinPath(dir, name) : "";
                    (inside ? checkFolder(inside) : Promise.resolve(null)).then(function (made) {
                        if (made && made.usable) {
                            status.appendChild(el("div", {className: "banner info"}, [
                                el("strong", {text: "That folder holds other files."}),
                                "frostroot can make a new folder for the image in it.",
                                actions([
                                    button("Use a new folder, " + name, {onClick: function () {
                                        useFolder(made.folder);
                                    }}),
                                    button("Choose another folder", {onClick: choose})
                                ])
                            ]));
                            return;
                        }
                        if (made && made.hasImage) {
                            offerOpen(made);
                            return;
                        }
                        status.appendChild(banner("bad", "That folder cannot take a new image.", stripped(check.problem)));
                    });
                });
            });
        }
        showChoice();
        return el("div", {className: "field"}, [
            el("span", {className: "label", text: "Where it is kept"}),
            el("div", {}, [shown, " "]),
            actions([
                button("Change…", {onClick: choose}),
                button("Use frostroot's own folder", {onClick: function () {
                    useFolder("");
                }})
            ]),
            status
        ]);
    }

    function saveNew(model, andBuild) {
        var body = {answers: answersOf(model)};
        if (model.folder) {
            body.folder = model.folder;
        }
        api("POST", "/api/images/new", body).then(function (answer) {
            var written = answer.body || {};
            if (!written.wrote) {
                clear(model.problems);
                model.problems.appendChild(banner("bad", "Nothing was saved.", writtenProblems(written) || errorOf(answer)));
                model.problems.scrollIntoView();
                return;
            }
            var dir = written.image.dir;
            if ((written.problems || []).length > 0) {
                setNotice("warn", "Saved, with something to look at.", writtenProblems(written));
            }
            loadImages().then(function () {
                if (andBuild) {
                    startJob("/api/jobs/build", {dir: dir, offline: false}).then(function (started) {
                        if (!started) {
                            window.location.hash = "#/image?dir=" + encode(dir);
                        }
                    });
                } else {
                    window.location.hash = "#/image?dir=" + encode(dir);
                }
            });
        });
    }

    // saveEdit writes the answers, as edit does. Whether the image then
    // changed since its last build is the server's to say, from the lock.
    function saveEdit(model) {
        api("POST", "/api/images/write", {dir: model.dir, answers: answersOf(model)}).then(function (answer) {
            var written = answer.body || {};
            if (!written.wrote) {
                clear(model.problems);
                model.problems.appendChild(banner("bad", "Nothing was saved.", writtenProblems(written) || errorOf(answer)));
                model.problems.scrollIntoView();
                return;
            }
            if ((written.problems || []).length > 0) {
                setNotice("warn", "Saved, with something to look at.", writtenProblems(written));
            }
            loadImages().then(function () {
                window.location.hash = "#/image?dir=" + encode(model.dir);
            });
        });
    }

    function drawForm(params, editing) {
        var current = newRender();
        var dir = editing ? params.get("dir") || "" : "";
        var path = editing ? "/api/form?dir=" + encode(dir) : "/api/form";
        Promise.all([api("GET", path), loadImages(), loadReadiness()]).then(function (answers) {
            if (!current()) {
                return;
            }
            var answer = answers[0];
            if (editing) {
                setWhere([imagesCrumb(), imageCrumb(dir), {text: "Change"}]);
            } else {
                setWhere([imagesCrumb(), {text: "New image"}]);
            }
            if (!answer.ok) {
                showError(errorOf(answer));
                return;
            }
            var model = {
                dir: dir,
                editing: editing,
                fields: answer.body.fields || [],
                folds: answer.body.folds || [""],
                values: answer.body.values || {},
                container: el("div"),
                problems: el("div"),
                preview: el("div"),
                summaries: [],
                idCount: 0,
                checkTimer: null,
                unchanged: false
            };
            if (model.folds.indexOf(foldMore) < 0) {
                model.folds.push(foldMore);
            }
            clear(screen);
            showNotice(screen);
            if (editing) {
                screen.appendChild(el("h1", {text: "Change " + imageName(dir)}));
                screen.appendChild(paragraph("These are " + imageName(dir) + "'s answers. Change what you need and save; the next build uses them.", "lead"));
            } else {
                screen.appendChild(el("h1", {text: "New image"}));
                screen.appendChild(paragraph("Name it and pick what goes in. Everything else already has a sensible answer; open a section to change it.", "lead"));
            }
            screen.appendChild(model.container);
            drawFields(model);
            if (!editing) {
                model.folder = "";
                screen.appendChild(folderChoice(model));
            }
            screen.appendChild(model.problems);
            screen.appendChild(model.preview);
            if (editing) {
                screen.appendChild(actions([
                    button("Save", {primary: true, big: true, onClick: function () {
                        saveEdit(model);
                    }}),
                    button("Cancel", {href: "#/image?dir=" + encode(dir)})
                ]));
            } else {
                var busy = jobRunning();
                screen.appendChild(actions([
                    button(busy ? "Create it" : "Create and build", {primary: true, big: true, onClick: function () {
                        saveNew(model, !busy);
                    }}),
                    busy ? null : button("Only save it", {onClick: function () {
                        saveNew(model, false);
                    }}),
                    // A window has no back button: this is the way home.
                    button("Cancel", {href: "#/"})
                ]));
                if (busy) {
                    screen.appendChild(paragraph(jobSentence(state.job) + " is running, so this image is only saved now: build it from its page once that is done.", "small muted"));
                }
            }
            checkAnswers(model);
        });
    }

    screens["new"] = function (params) {
        drawForm(params, false);
    };

    screens["edit"] = function (params) {
        drawForm(params, true);
    };

    // ---- An image ----

    function summaryGrid(rows) {
        var grid = el("dl", {className: "summary-grid"});
        rows.forEach(function (row) {
            if (!row) {
                return;
            }
            grid.appendChild(el("dt", {text: row[0]}));
            grid.appendChild(el("dd", {}, row.slice(1)));
        });
        return grid;
    }

    function packagesOf(values) {
        var names = (Array.isArray(values.packages) ? values.packages : []).concat(splitNames(values.other_packages));
        return names;
    }

    function startBuild(dir, offline) {
        return startJob("/api/jobs/build", {dir: dir, offline: !!offline});
    }

    function startVendor(dir) {
        return startJob("/api/jobs/vendor", {dir: dir, prune: false});
    }

    screens["image"] = function (params) {
        var current = newRender();
        var dir = params.get("dir") || "";
        Promise.all([
            api("GET", "/api/image?dir=" + encode(dir)),
            api("GET", "/api/form?dir=" + encode(dir)),
            loadSession(),
            loadReadiness(),
            loadImages()
        ]).then(function (answers) {
            if (!current()) {
                return;
            }
            var answer = answers[0];
            setWhere([imagesCrumb(), {text: answer.ok ? answer.body.name || baseName(dir) : baseName(dir)}]);
            if (!answer.ok) {
                showError(errorOf(answer));
                return;
            }
            var image = answer.body;
            var values = answers[1].ok ? answers[1].body.values || {} : {};
            var busy = jobRunning();
            clear(screen);
            showNotice(screen);
            if (busy) {
                screen.appendChild(jobBanner());
            }
            screen.appendChild(el("h1", {text: image.name || baseName(dir)}));
            if (image.problem) {
                screen.appendChild(banner("bad", "frostroot cannot read this image's recipe.", image.problem));
                screen.appendChild(actions([
                    canShowFolders() ? button("Show in folder", {primary: true, onClick: function () {
                        showInFolder(dir);
                    }}) : button("Back to images", {primary: true, href: "#/"})
                ]));
                return;
            }
            var lead = image.built ? "Built " + formatWhen(image.lockedAt) : "Not built yet.";
            if (image.built && image.vendored) {
                lead += " · rebuildable offline";
            }
            screen.appendChild(paragraph(lead, "lead"));
            var changedSince = !!image.changed;
            if (changedSince) {
                screen.appendChild(banner("warn", "Changed since the last build.", "Build it to get the changes; the next build downloads what it needs again. An exact rebuild would refuse the changed description."));
                screen.appendChild(fold("What frostroot said", "", [logBlock(stripped(image.changedBecause))]));
            }
            var user = values.user_name ? values.user_name + (values.sudo ? ", with passwordless sudo" : ", without sudo") + (values.start_as_root ? ", starts as root" : "") : "";
            var packages = packagesOf(values);
            var built = null;
            if (image.built) {
                built = ["Built file", baseName(image.output) + ", " + formatBytes(image.outputSize)];
                if (canShowFolders()) {
                    built.push(" · ", el("a", {href: "#", text: "Show in folder", onClick: function (event) {
                        event.preventDefault();
                        showInFolder(dir, image.output);
                    }}));
                }
            }
            screen.appendChild(summaryGrid([
                ["System", describeImage(image)],
                user ? ["User", user] : null,
                ["Packages", packages.length ? packages.join(", ") : "none"],
                built,
                image.vendored ? ["Offline copy", "every package" + (image.vendoredBytes ? ", " + formatBytes(image.vendoredBytes) : "") + ", in the image's folder"] : null
            ]));
            var importable = onWindows() && image.target !== "disk" && image.built;
            var buttons = [];
            var after = null;
            if (!image.built || changedSince || !image.locked) {
                buttons.push(button("Build", {primary: true, big: true, disabled: busy, onClick: function () {
                    startBuild(dir, false);
                }}));
                if (!image.built) {
                    after = paragraph("A build takes 5 to 15 minutes; frostroot says when it is done.", "small muted");
                }
            } else if (image.vendored) {
                buttons.push(button("Rebuild exactly", {primary: true, big: true, disabled: busy, onClick: function () {
                    startBuild(dir, true);
                }}));
                if (importable) {
                    buttons.push(button("Import into WSL", {href: "#/import?dir=" + encode(dir)}));
                }
                after = el("p", {className: "small muted"}, [
                    "\"Rebuild exactly\" needs no network and makes the same file, byte for byte. ",
                    el("a", {href: "#", text: "Update packages and rebuild", onClick: function (event) {
                        event.preventDefault();
                        if (!busy) {
                            startBuild(dir, false);
                        }
                    }}),
                    " gets the newest versions instead, online."
                ]);
            } else {
                buttons.push(button("Make it rebuildable offline", {primary: true, big: true, disabled: busy, onClick: function () {
                    startVendor(dir);
                }}));
                if (importable) {
                    buttons.push(button("Import into WSL", {href: "#/import?dir=" + encode(dir)}));
                }
                buttons.push(button("Build again", {disabled: busy, onClick: function () {
                    startBuild(dir, false);
                }}));
                after = paragraph("\"Make it rebuildable offline\" downloads every package this build used into the image's folder, so it can be built again, byte for byte, years from now or on a machine with no network.", "small muted");
            }
            buttons.push(button("Change…", {href: "#/edit?dir=" + encode(dir)}));
            screen.appendChild(actions(buttons));
            if (after) {
                screen.appendChild(after);
            }
        });
    };

    // ---- A job as it runs ----

    var guestStepCount = 7;

    var runningLeads = {
        "build": "You can keep working; frostroot tells you when it's done. Closing this window doesn't stop the build.",
        "offline-build": "From the packages in its folder. Nothing is downloaded. Closing this window doesn't stop it.",
        "vendor": "Every package goes into the image's folder, checked against the versions written down at the build. If you stop, the next run picks up where this one stopped.",
        "guest-fetch": "You can keep using the PC. It is checked against the checksum this frostroot expects; nothing is kept if it stops halfway.",
        "import": "Windows is unpacking it. This takes a minute or so."
    };

    function runningTitle(job) {
        var name = imageName(job.dir);
        switch (job.name) {
        case "build":
            return "Building " + name;
        case "offline-build":
            return "Rebuilding " + name + " exactly";
        case "vendor":
            return "Making " + name + " rebuildable offline";
        case "guest-fetch":
            return "Getting the guest image";
        case "import":
            return "Importing " + name + " into WSL";
        default:
            return "Working";
        }
    }

    function checkRow(title, mark) {
        var row = el("li", {}, [el("span", {className: "mark " + mark}), el("div", {className: "body"}, [el("div", {className: "title", text: title})])]);
        row.mark = row.firstChild;
        row.body = row.lastChild;
        return row;
    }

    function addLog(view, text) {
        if (!text) {
            return;
        }
        view.log.appendChild(document.createTextNode(String(text).replace(/\n?$/, "\n")));
        view.logLines += 1;
        if (view.logLines > 4000) {
            view.log.removeChild(view.log.firstChild);
            view.logLines -= 1;
        }
        if (view.follow) {
            view.log.scrollTop = view.log.scrollHeight;
        }
    }

    function updateBar(view) {
        var fraction = 0;
        if (view.phaseOrder.length > 0) {
            var finished = view.phaseOrder.filter(function (phase) {
                return view.finished[phase];
            }).length;
            var partial = view.currentPhase && !view.finished[view.currentPhase] ? view.fraction : 0;
            fraction = (finished + partial) / view.phaseOrder.length;
        } else if (view.steps > 0) {
            fraction = (view.steps - 1) / guestStepCount;
        } else if (view.percent !== null) {
            fraction = view.percent / 100;
        }
        view.bar.style.width = Math.max(0, Math.min(100, Math.round(fraction * 100))) + "%";
    }

    function phaseContainer(view) {
        return view.buildRow ? view.buildRow.substeps : view.checklist;
    }

    function addPhase(view, phase) {
        if (view.phaseItems[phase]) {
            return view.phaseItems[phase];
        }
        var item;
        if (view.buildRow) {
            item = el("li", {text: phase});
        } else {
            item = checkRow(phase, "wait");
        }
        view.phaseItems[phase] = item;
        view.phaseOrder.push(phase);
        phaseContainer(view).appendChild(item);
        return item;
    }

    function markPhase(view, phase, how) {
        var item = addPhase(view, phase);
        if (item.mark) {
            item.mark.className = "mark " + (how === "done" ? "ok" : "run");
        } else {
            item.className = how;
        }
    }

    function applyEvent(view, event) {
        switch (event.kind) {
        case "started":
            addLog(view, event.text);
            (event.phases || []).forEach(function (phase) {
                addPhase(view, phase);
            });
            break;
        case "step":
            if (view.lastStep) {
                view.lastStep.mark.className = "mark ok";
            }
            var row = checkRow(stripped(event.text), "run");
            if (event.step === "build") {
                row.substeps = el("ul", {className: "substeps"});
                row.body.appendChild(row.substeps);
                view.buildRow = row;
            }
            view.checklist.appendChild(row);
            view.lastStep = row;
            view.steps += 1;
            view.label.textContent = stripped(event.text);
            addLog(view, event.text);
            updateBar(view);
            break;
        case "phase-started":
            if (view.currentPhase && view.currentPhase !== event.phase && !view.finished[view.currentPhase]) {
                markPhase(view, view.currentPhase, "done");
            }
            view.currentPhase = event.phase;
            view.fraction = 0;
            markPhase(view, event.phase, "now");
            view.label.textContent = event.phase;
            updateBar(view);
            break;
        case "phase-finished":
            view.finished[event.phase] = true;
            markPhase(view, event.phase, "done");
            updateBar(view);
            break;
        case "progress":
            view.fraction = event.total > 0 ? event.done / event.total : 0;
            view.label.textContent = event.phase + (event.summary ? ": " + event.summary : "");
            updateBar(view);
            break;
        case "log":
            addLog(view, event.text);
            break;
        case "log-file":
            view.logFile.textContent = "The whole log goes to " + stripped(event.text) + ".";
            view.logFile.classList.remove("hidden");
            addLog(view, event.text);
            break;
        case "note":
            addLog(view, event.text);
            if (view.job.name === "guest-fetch") {
                // guest fetch says how far it is in a note at every tenth,
                // its only progress.
                var tenth = /(\d{1,3})% of /.exec(event.text || "");
                if (tenth) {
                    view.percent = Number(tenth[1]);
                    updateBar(view);
                }
            }
            if (stripped(event.text)) {
                view.label.textContent = stripped(event.text);
            }
            break;
        case "result":
            addLog(view, event.text);
            break;
        case "cannot-cancel":
            view.cancelBox.textContent = "";
            view.cancelBox.appendChild(paragraph(stripped(event.text) + ".", "small muted"));
            break;
        default:
            addLog(view, event.text);
        }
    }

    function cancelJob() {
        api("POST", "/api/jobs/cancel", {}).then(function (answer) {
            if (!answer.ok && answer.status !== 409) {
                setNotice("bad", "It could not be stopped.", errorOf(answer));
                render();
            } else if (answer.status === 409) {
                setNotice("warn", "It cannot be stopped now.", errorOf(answer));
                render();
            }
        });
    }

    function drawRunning(job) {
        var stopping = job.state === "stopping";
        var view = {
            job: job,
            phaseItems: {},
            phaseOrder: [],
            finished: {},
            currentPhase: "",
            fraction: 0,
            steps: 0,
            percent: null,
            lastStep: null,
            buildRow: null,
            bar: el("span"),
            label: el("span", {text: "Starting"}),
            checklist: el("ul", {className: "checklist"}),
            log: el("pre", {className: "log"}),
            logLines: 0,
            logFile: el("p", {className: "small muted hidden"}),
            cancelBox: el("div", {className: "actions"}),
            follow: true
        };
        view.log.addEventListener("scroll", function () {
            view.follow = view.log.scrollTop + view.log.clientHeight >= view.log.scrollHeight - 4;
        });
        showNotice(screen);
        if (stopping) {
            screen.appendChild(el("h1", {text: "Stopping…"}));
            screen.appendChild(paragraph("frostroot is cleaning up after itself so that nothing half-made is left behind. This takes a few seconds, sometimes a minute.", "lead"));
        } else {
            screen.appendChild(el("h1", {text: runningTitle(job)}));
            screen.appendChild(paragraph(runningLeads[job.name] || "", "lead"));
        }
        screen.appendChild(el("div", {className: "progress"}, [view.bar]));
        screen.appendChild(el("div", {className: "progress-label"}, [view.label, el("span", {text: job.name === "offline-build" ? "no network needed" : ""})]));
        screen.appendChild(view.checklist);
        var details = fold("Details", "", [view.log, view.logFile], state.detailsOpen);
        details.addEventListener("toggle", function () {
            state.detailsOpen = details.open;
        });
        screen.appendChild(details);
        screen.appendChild(view.cancelBox);
        if (stopping) {
            view.cancelBox.appendChild(paragraph("Waiting for it to clean up. There is nothing to press.", "small muted"));
        } else if (!job.cancellable) {
            view.cancelBox.appendChild(paragraph((job.cannotCancel || "It can no longer be stopped") + ".", "small muted"));
        } else {
            view.cancelBox.appendChild(button(job.name === "vendor" ? "Stop" : "Cancel", {danger: job.name !== "vendor", onClick: cancelJob}));
        }
        state.view = view;
        state.events.forEach(function (event) {
            applyEvent(view, event);
        });
        updateBar(view);
    }

    // ---- How a job ended ----

    function logText(job) {
        var lines = [];
        state.events.forEach(function (event) {
            if (event.text) {
                lines.push(String(event.text).replace(/\n$/, ""));
            }
        });
        var failure = job.outcome && job.outcome.failure;
        if (failure) {
            lines.push("", failure.message || "");
            if (failure.explanation) {
                lines.push(failure.explanation);
            }
            if (failure.keptWorkDir) {
                lines.push("work directory: " + failure.keptWorkDir);
            }
            if (failure.logsDir) {
                lines.push("logs: " + failure.logsDir);
            }
        }
        return lines.join("\n") + "\n";
    }

    function saveLog(job) {
        var blob = new Blob([logText(job)], {type: "text/plain"});
        var address = URL.createObjectURL(blob);
        var link = el("a", {href: address});
        link.download = "frostroot-" + job.name + ".log";
        document.body.appendChild(link);
        link.click();
        document.body.removeChild(link);
        window.setTimeout(function () {
            URL.revokeObjectURL(address);
        }, 10000);
    }

    // notesOf returns what the job said in notes: for a build in the guest
    // that stopped on something to fix, the guest's own lines.
    function notesOf() {
        var lines = [];
        var inGuest = false;
        state.events.forEach(function (event) {
            if (event.kind === "step") {
                inGuest = event.step === "build";
            } else if (event.kind === "note" && inGuest) {
                lines.push(String(event.text).replace(/\n$/, ""));
            }
        });
        return lines;
    }

    function filecard(job, result, image) {
        var size = image && image.built ? formatBytes(image.outputSize) + " · " : "";
        return el("div", {className: "filecard"}, [
            el("div", {className: "icon"}),
            el("div", {className: "body"}, [
                el("div", {className: "name", text: baseName(result.output)}),
                el("div", {className: "detail", text: size + "in the image's folder"})
            ]),
            canShowFolders() && job.dir ? button("Show in folder", {onClick: function () {
                showInFolder(job.dir, image ? image.output : "");
            }}) : null
        ]);
    }

    function warnings(result) {
        if (!result.warnings || result.warnings.length === 0) {
            return null;
        }
        return banner("warn", "frostroot says:", result.warnings.join("\n"));
    }

    function drawSucceeded(job, result) {
        var dir = job.dir;
        var name = imageName(dir);
        var image = imageOf(dir);
        var isDisk = image && image.target === "disk";
        var importable = onWindows() && !isDisk;
        if (job.name === "build" || job.name === "offline-build") {
            if (job.name === "build") {
                screen.appendChild(banner("ok", name + " is ready.", (result.packages ? result.packages + " packages, every" : "Every") + " exact version written down, so it can be built the same again."));
            } else {
                screen.appendChild(banner("ok", name + " is rebuilt, exactly as before.", result.reproducible ? "Every package as written down. Every offline build of " + name + " makes this same file, byte for byte." : "Every package as written down."));
            }
            var shown = warnings(result);
            if (shown) {
                screen.appendChild(shown);
            }
            screen.appendChild(filecard(job, result, image));
            var buttons = [];
            if (importable) {
                buttons.push(button("Import into WSL", {primary: true, big: true, href: "#/import?dir=" + encode(dir)}));
            } else if (isDisk && canShowFolders()) {
                buttons.push(button("Show in folder", {primary: true, big: true, onClick: function () {
                    showInFolder(dir, image.output);
                }}));
            }
            if (job.name === "offline-build" || (image && image.vendored)) {
                buttons.push(button("Back to " + name, {primary: buttons.length === 0, href: "#/image?dir=" + encode(dir)}));
            }
            screen.appendChild(actions(buttons));
            if (importable) {
                screen.appendChild(paragraph("Adds " + name + " to this PC's WSL, as its own Linux, next to any you have.", "small muted"));
            } else if (isDisk) {
                screen.appendChild(paragraph("Write it to a disk, or attach it to a VM, and boot with Secure Boot on.", "small muted"));
            }
            if (job.name === "build" && !(image && image.vendored)) {
                screen.appendChild(el("h2", {text: "Make it rebuildable offline"}));
                screen.appendChild(paragraph("Downloads every package this build used into the image's folder, so it can be built again, byte for byte, years from now or on a machine with no network.", "small"));
                screen.appendChild(button("Make it rebuildable offline", {primary: buttons.length === 0, onClick: function () {
                    startVendor(dir);
                }}));
            }
            return;
        }
        if (job.name === "vendor") {
            var counted = result.packages + " packages" + (result.pythonPackages ? " and " + result.pythonPackages + " Python packages" : "");
            screen.appendChild(banner("ok", name + " can now be rebuilt without the network.", counted + " are in the image's folder (" + result.downloaded + " downloaded now). Copy the whole folder to another computer, or commit it, and it builds there the same, byte for byte."));
            screen.appendChild(actions([
                button("Back to " + name, {primary: true, href: "#/image?dir=" + encode(dir)}),
                canShowFolders() ? button("Show in folder", {onClick: function () {
                    showInFolder(dir, "vendor");
                }}) : null
            ]));
            return;
        }
        if (job.name === "guest-fetch") {
            screen.appendChild(banner("ok", result.alreadyThere ? "The guest image was already in place." : "The guest image is in place.", "frostroot can build on this PC now."));
            var then = window.sessionStorage.getItem("frostroot-then-build") || "";
            window.sessionStorage.removeItem("frostroot-then-build");
            if (then && imageOf(then)) {
                screen.appendChild(actions([button("Build " + imageName(then), {primary: true, big: true, onClick: function () {
                    startBuild(then, false);
                }}), button("Back to images", {href: "#/"})]));
            } else {
                screen.appendChild(actions([button("Back to images", {primary: true, href: "#/"})]));
            }
            return;
        }
        if (job.name === "import") {
            screen.appendChild(banner("ok", (result.name || name) + " is in WSL.", "You can open it from the Start menu's WSL entries or with wsl -d " + (result.name || name) + "."));
            var leftovers = warnings(result);
            if (leftovers) {
                screen.appendChild(leftovers);
            }
            screen.appendChild(actions([
                button("Back to " + name, {primary: true, href: "#/image?dir=" + encode(dir)}),
                image && !image.vendored ? button("Make it rebuildable offline", {onClick: function () {
                    startVendor(dir);
                }}) : null
            ]));
        }
    }

    function drawInterrupted(job, failure) {
        var dir = job.dir;
        var name = imageName(dir);
        if (job.name === "build" || job.name === "offline-build") {
            screen.appendChild(el("h1", {text: "Build stopped"}));
            screen.appendChild(paragraph("Nothing was written. Your image and any earlier build of it are as they were.", "lead"));
            screen.appendChild(actions([
                button("Build again", {primary: true, onClick: function () {
                    startBuild(dir, job.name === "offline-build");
                }}),
                button("Back to " + name, {href: "#/image?dir=" + encode(dir)})
            ]));
        } else if (job.name === "vendor") {
            screen.appendChild(el("h1", {text: "Stopped"}));
            screen.appendChild(paragraph("What was downloaded stays in the image's folder; the next run picks up where this one stopped.", "lead"));
            screen.appendChild(actions([
                button("Go on", {primary: true, onClick: function () {
                    startVendor(dir);
                }}),
                button("Back to " + name, {href: "#/image?dir=" + encode(dir)})
            ]));
        } else if (job.name === "guest-fetch") {
            screen.appendChild(el("h1", {text: "Stopped"}));
            screen.appendChild(paragraph("Nothing of the guest image was kept.", "lead"));
            screen.appendChild(actions([button("Get the guest image", {primary: true, href: "#/guest"}), button("Back to images", {href: "#/"})]));
        } else {
            screen.appendChild(el("h1", {text: "Stopped"}));
            screen.appendChild(paragraph(stripped(failure.message), "lead"));
            screen.appendChild(actions([button("Back to " + name, {primary: true, href: "#/image?dir=" + encode(dir)})]));
        }
    }

    // retryJob starts the job that ended again, as it was asked.
    function retryJob(job) {
        if (job.name === "build" || job.name === "offline-build") {
            startBuild(job.dir, job.name === "offline-build");
        } else if (job.name === "vendor") {
            startVendor(job.dir);
        } else if (job.name === "guest-fetch") {
            window.location.hash = "#/guest";
        } else if (job.name === "import") {
            window.location.hash = "#/import?dir=" + encode(job.dir);
        }
    }

    function tryAgain(job, primary) {
        return button("Try again", {primary: primary, onClick: function () {
            retryJob(job);
        }});
    }

    function changeButton(job) {
        return job.dir ? button("Change…", {href: "#/edit?dir=" + encode(job.dir)}) : null;
    }

    // writeThenBuild changes the image's answers, as edit does, and builds.
    function writeThenBuild(dir, answers, status) {
        api("POST", "/api/images/write", {dir: dir, answers: answers}).then(function (answer) {
            var written = answer.body || {};
            if (!written.wrote) {
                status.textContent = writtenProblems(written) || errorOf(answer);
                return;
            }
            startBuild(dir, false);
        });
    }

    function removeMissingAndBuild(dir, missing, status) {
        api("GET", "/api/form?dir=" + encode(dir)).then(function (answer) {
            if (!answer.ok) {
                status.textContent = errorOf(answer);
                return;
            }
            var values = answer.body.values || {};
            var answers = {};
            if (Array.isArray(values.packages)) {
                answers.packages = values.packages.filter(function (name) {
                    return missing.indexOf(name) < 0;
                });
            }
            if (typeof values.other_packages === "string") {
                answers.other_packages = splitNames(values.other_packages).filter(function (name) {
                    return missing.indexOf(name) < 0;
                }).join(" ");
            }
            writeThenBuild(dir, answers, status);
        });
    }

    // certificateFix asks for the network's certificate after a failure
    // on one: into the image for an Ubuntu image's build, and for this one
    // run otherwise, as --ca-bundle.
    function certificateIntoImage(job) {
        var image = imageOf(job.dir);
        return (job.name === "build" || job.name === "offline-build") && image && image.distro === "ubuntu";
    }

    function certificateFix(job, status) {
        var intoImage = certificateIntoImage(job);
        pick({
            title: "Choose your network's certificate",
            lead: intoImage ? "It is copied into the image's folder, and the image trusts it too." : "It is used for this run only. A .pem or .crt file.",
            files: intoImage ? ".pem,.crt,.cer,.der" : ".pem,.crt"
        }).then(function (file) {
            if (file) {
                useCertificateFile(job, file, status);
            }
        });
    }

    // storeOffer asks the server for the authority this PC's own store
    // holds that signed what the failing host presented, and offers it,
    // said as text, before the file. Using it does what choosing its file
    // does. It fills holder, and leaves it empty when there is none.
    function storeOffer(job, holder, status, onFound) {
        api("GET", "/api/certificates/store").then(function (answer) {
            if (!answer.ok || !answer.body || !answer.body.found || !document.body.contains(holder)) {
                return;
            }
            var offer = answer.body;
            var subject = offer.subject;
            holder.appendChild(el("h2", {text: "This PC already trusts your network's certificate"}));
            holder.appendChild(paragraph("Your network re-signs secure connections with a certificate called " + subject + ", which this PC already trusts. Use it for frostroot too?", "lead"));
            holder.appendChild(summaryGrid([
                ["Subject", subject],
                ["Issued by", offer.issuer],
                ["Valid", formatWhen(offer.notBefore) + " to " + formatWhen(offer.notAfter)],
                ["SHA-256", el("span", {className: "mono", text: offer.sha256})],
                ["Seen on", offer.host]
            ]));
            holder.appendChild(actions([button("Use it", {primary: true, onClick: function () {
                api("POST", "/api/certificates/store/save", {sha256: offer.sha256}).then(function (saved) {
                    if (!saved.ok) {
                        status.textContent = errorOf(saved);
                        return;
                    }
                    useCertificateFile(job, saved.body.file, status);
                });
            }})]));
            holder.appendChild(paragraph(certificateIntoImage(job) ? "It is copied into the image's folder, and the image trusts it too." : "It is used for this run only.", "small muted"));
            if (onFound) {
                onFound();
            }
        });
    }

    // useCertificateFile trusts the certificate in file as the failed job
    // needs it: copied into an Ubuntu image's folder, or for this run.
    function useCertificateFile(job, file, status) {
        if (!certificateIntoImage(job)) {
            if (job.name === "vendor") {
                startJob("/api/jobs/vendor", {dir: job.dir, prune: false, caBundle: file});
            } else if (job.name === "guest-fetch") {
                startJob("/api/jobs/guest-fetch", {caBundle: file});
            } else {
                startJob("/api/jobs/build", {dir: job.dir, offline: job.name === "offline-build", caBundle: file});
            }
            return;
        }
        api("POST", "/api/certificates/add", {dir: job.dir, file: file}).then(function (added) {
            if (!added.ok) {
                status.textContent = errorOf(added);
                return;
            }
            api("GET", "/api/form?dir=" + encode(job.dir)).then(function (answer) {
                var names = splitNames(answer.ok ? answer.body.values.certificates : "");
                if (names.indexOf(added.body.path) < 0) {
                    names.push(added.body.path);
                }
                writeThenBuild(job.dir, {certificates: names.join(" ")}, status);
            });
        });
    }

    function drawFailed(job, failure) {
        var dir = job.dir;
        var name = imageName(dir);
        var image = imageOf(dir);
        var status = el("p", {className: "small", text: ""});
        var isBuild = job.name === "build" || job.name === "offline-build";
        var nothing = isBuild ? "Nothing was written; an earlier build of " + name + " is as it was." : "";
        switch (failure.kind) {
        case "no-guest":
            screen.appendChild(banner("bad", "The build didn't start: this frostroot needs its guest image.", "Nothing was written."));
            screen.appendChild(el("h1", {text: "Get the guest image"}));
            screen.appendChild(paragraph("The Linux machine frostroot builds in is missing, or is the one an older frostroot used. Get the one this version expects; then build again.", "lead"));
            screen.appendChild(actions([button("Get the guest image", {primary: true, onClick: function () {
                window.sessionStorage.setItem("frostroot-then-build", dir || "");
                window.location.hash = "#/guest";
            }})]));
            screen.appendChild(whatFrostrootSaid(failure));
            return;
        case "no-qemu":
        case "qemu-version":
            screen.appendChild(banner("bad", failure.kind === "no-qemu" ? "The build didn't start: frostroot cannot find QEMU." : "The build didn't start: this QEMU is not the version frostroot needs.", "Nothing was written."));
            screen.appendChild(el("h1", {text: "QEMU"}));
            screen.appendChild(paragraph("frostroot builds inside a Linux machine that QEMU runs. Put QEMU where frostroot says, then build again.", "lead"));
            screen.appendChild(whatFrostrootSaid(failure, true));
            screen.appendChild(actions([tryAgain(job, true)]));
            return;
        case "no-room":
        case "disk-too-small":
            screen.appendChild(banner("bad", "The build didn't start: not enough free disk.", "Nothing was written."));
            screen.appendChild(el("h1", {text: "Free up some disk"}));
            screen.appendChild(paragraph("A build needs room while it runs, and gives it back when it ends. Empty the Recycle Bin, or remove large files you don't need, then try again. frostroot's own words say how much:", "lead"));
            screen.appendChild(logBlock(stripped(failure.message)));
            screen.appendChild(actions([tryAgain(job, true)]));
            return;
        case "package-missing":
            var missing = failure.missing || [];
            screen.appendChild(banner("bad", "The build stopped: " + (missing.length === 1 ? "a package no repository has." : "packages no repository has."), "Nothing was written."));
            screen.appendChild(el("h1", {text: "Remove " + (missing.length === 1 ? missing[0] : "them") + "?"}));
            screen.appendChild(paragraph("It may be spelled differently, belong to another release, or come from a software source the image doesn't have. Remove it and build, or change the packages.", "lead"));
            screen.appendChild(el("div", {className: "chips"}, missing.map(function (missingName) {
                return el("span", {className: "chip", text: missingName});
            })));
            screen.appendChild(actions([
                button("Remove " + (missing.length === 1 ? "it" : "them") + " and build", {primary: true, onClick: function () {
                    removeMissingAndBuild(dir, missing, status);
                }}),
                button("Change packages…", {href: "#/edit?dir=" + encode(dir)})
            ]));
            screen.appendChild(status);
            screen.appendChild(whatFrostrootSaid(failure));
            return;
        case "archive-unreachable":
        case "mirror-unreachable":
            var mirrorable = image && image.distro === "ubuntu" && image.target !== "disk";
            var named = failure.kind === "mirror-unreachable";
            screen.appendChild(banner("bad", named ? "The build stopped: the mirror this image names did not answer, or lacks its release." : "The build stopped: the archive can't be reached from this network.", "Nothing was written."));
            screen.appendChild(el("h1", {text: mirrorable && !named ? "Does this network have its own Ubuntu mirror?" : "The packages can't be fetched"}));
            screen.appendChild(paragraph(mirrorable && !named ?
                "Networks without the internet often keep a copy of Ubuntu's archive. Ask IT for its address, enter it once, and every build of " + name + " uses it." :
                "Check that this PC is on the network the image needs (or its VPN), then try again.", "lead"));
            if (mirrorable) {
                var mirror = el("input", {type: "text", id: "mirror"});
                var mirrorBox = el("div", {className: "field" + (named ? " hidden" : "")}, [
                    el("label", {htmlFor: "mirror", text: "Mirror address"}),
                    help("The address IT gives you, starting with http or https. The mirror is yours to trust: no signature on it is checked, in the build or in the image."),
                    mirror
                ]);
                screen.appendChild(mirrorBox);
                var use = button("Use this mirror and build", {primary: !named, onClick: function () {
                    if (mirrorBox.classList.contains("hidden")) {
                        mirrorBox.classList.remove("hidden");
                        mirror.focus();
                        return;
                    }
                    writeThenBuild(dir, {archive_url: mirror.value.trim()}, status);
                }});
                screen.appendChild(actions(named ? [tryAgain(job, true), use] : [use, tryAgain(job, false)]));
            } else {
                screen.appendChild(actions([tryAgain(job, true)]));
            }
            screen.appendChild(status);
            screen.appendChild(whatFrostrootSaid(failure));
            return;
        case "certificate":
            screen.appendChild(banner("warn", "The download was stopped by this network.", "This network puts its own certificate on secure connections, which many company networks do to inspect traffic. frostroot doesn't trust that certificate yet."));
            var fromStore = el("div");
            screen.appendChild(fromStore);
            var fileHeading = el("h1", {text: "Choose your network's certificate"});
            var fileButton = button("Choose the certificate file…", {primary: true, onClick: function () {
                certificateFix(job, status);
            }});
            screen.appendChild(fileHeading);
            screen.appendChild(paragraph("Your IT department has it: ask for the root certificate of the proxy, as a .pem, .crt or .cer file. frostroot keeps trusting everything it trusted before and adds this one.", "lead"));
            screen.appendChild(actions([fileButton, tryAgain(job, false)]));
            if (failure.host) {
                storeOffer(job, fromStore, status, function () {
                    fileHeading.textContent = "Or choose a certificate file";
                    fileButton.classList.remove("primary");
                });
            }
            screen.appendChild(status);
            if (job.name === "guest-fetch") {
                // guest fetch --insecure: only for the guest image, whose
                // pinned checksum decides what is kept; never for a build.
                screen.appendChild(fold("I can't get the certificate", "", [
                    paragraph("You can download the guest image without checking the connection. The image itself is still checked against the checksum this frostroot expects, so a changed image is refused either way. Builds will still need the certificate later, to reach Ubuntu's sources over secure connections.", "small"),
                    button("Download without checking the connection", {onClick: function () {
                        startJob("/api/jobs/guest-fetch", {insecure: true});
                    }})
                ]));
            }
            screen.appendChild(whatFrostrootSaid(failure));
            return;
        case "in-guest":
            var lines = notesOf();
            screen.appendChild(banner("bad", "The build in the guest stopped on something you can fix.", nothing));
            if (failure.host) {
                var guestStore = el("div");
                screen.appendChild(guestStore);
                screen.appendChild(status);
                storeOffer(job, guestStore, status);
            }
            screen.appendChild(el("h1", {text: "What frostroot said in the guest"}));
            screen.appendChild(paragraph("These are its own lines; the fix is in them.", "lead"));
            screen.appendChild(logBlock(lines.length ? lines.join("\n") : stripped(failure.message)));
            screen.appendChild(actions([changeButton(job) ? button("Change…", {primary: true, href: "#/edit?dir=" + encode(dir)}) : null, tryAgain(job, !dir)]));
            screen.appendChild(whatFrostrootSaid(failure));
            return;
        case "lock-mismatch":
        case "no-lock":
            screen.appendChild(banner("warn", failure.kind === "no-lock" ? "There is no build to rebuild exactly yet." : "The image changed since its last build.", "An exact rebuild needs the versions a build wrote down."));
            screen.appendChild(el("h1", {text: "Build it first"}));
            screen.appendChild(paragraph("A build gets the packages and writes their versions down; then it can be rebuilt exactly.", "lead"));
            screen.appendChild(actions([button("Build", {primary: true, onClick: function () {
                startBuild(dir, false);
            }}), changeButton(job)]));
            screen.appendChild(whatFrostrootSaid(failure));
            return;
        case "pool-incomplete":
        case "pool-read":
            screen.appendChild(banner("warn", "The offline copy is not complete.", "Nothing was written."));
            screen.appendChild(el("h1", {text: "Make it rebuildable offline again"}));
            screen.appendChild(paragraph("Some packages the exact rebuild needs are missing from the image's folder. Fetching them again needs the network once.", "lead"));
            screen.appendChild(actions([button("Make it rebuildable offline", {primary: true, onClick: function () {
                startVendor(dir);
            }})]));
            screen.appendChild(whatFrostrootSaid(failure, true));
            return;
        case "recipe":
            screen.appendChild(banner("bad", "The image's description has a problem.", nothing));
            screen.appendChild(el("h1", {text: "Change " + name}));
            screen.appendChild(logBlock(stripped(failure.message)));
            screen.appendChild(actions([dir ? button("Change…", {primary: true, href: "#/edit?dir=" + encode(dir)}) : null, tryAgain(job, !dir)]));
            return;
        case "failed":
            screen.appendChild(banner("bad", isBuild ? "The build failed." : "It failed.", nothing));
            if (failure.host) {
                var failedStore = el("div");
                screen.appendChild(failedStore);
                screen.appendChild(status);
                storeOffer(job, failedStore, status);
            }
            screen.appendChild(el("h1", {text: isBuild ? "The build failed" : "It did not finish"}));
            screen.appendChild(paragraph("What frostroot said:", "lead"));
            screen.appendChild(logBlock(failure.message + (failure.explanation ? "\n" + failure.explanation : "")));
            var full = el("div", {className: "hidden"}, [logBlock(logText(job))]);
            screen.appendChild(actions([
                button("Show log", {primary: true, onClick: function () {
                    full.classList.toggle("hidden");
                }}),
                tryAgain(job, false),
                button("Save the log for IT…", {onClick: function () {
                    saveLog(job);
                }})
            ]));
            screen.appendChild(full);
            if (failure.keptWorkDir || failure.logsDir) {
                screen.appendChild(paragraph("frostroot kept " + [failure.keptWorkDir, failure.logsDir].filter(Boolean).join(" and ") + " to look at.", "small muted"));
            }
            return;
        default:
            screen.appendChild(banner("bad", isBuild ? "The build didn't finish: something to fix first." : "Something to fix first.", nothing));
            screen.appendChild(el("h1", {text: "What frostroot said"}));
            screen.appendChild(logBlock(stripped(failure.message) + (failure.explanation ? "\n" + failure.explanation : "")));
            screen.appendChild(actions([tryAgain(job, true), changeButton(job)]));
        }
    }

    screens["job"] = function () {
        var current = newRender();
        Promise.all([loadSession(), loadReadiness(), loadImages()]).then(function () {
            if (!current()) {
                return;
            }
            clear(screen);
            var job = state.job;
            if (!job) {
                setWhere([imagesCrumb()]);
                screen.appendChild(el("h1", {text: "Nothing is running"}));
                screen.appendChild(actions([button("Back to images", {primary: true, href: "#/"})]));
                return;
            }
            setWhere(job.dir ? [imagesCrumb(), imageCrumb(job.dir)] : [imagesCrumb()]);
            setTitle(jobSentence(job));
            if (jobRunning()) {
                drawRunning(job);
                return;
            }
            showNotice(screen);
            var outcome = job.outcome || {};
            if (outcome.result) {
                drawSucceeded(job, outcome.result);
            } else if (outcome.failure && outcome.failure.kind === "interrupted") {
                drawInterrupted(job, outcome.failure);
            } else if (outcome.failure) {
                drawFailed(job, outcome.failure);
            }
        });
    };

    // ---- The guest image ----

    screens["guest"] = function () {
        var current = newRender();
        Promise.all([loadReadiness()]).then(function () {
            if (!current()) {
                return;
            }
            setWhere([imagesCrumb(), {text: "Guest image"}]);
            clear(screen);
            showNotice(screen);
            screen.appendChild(el("h1", {text: "Get the guest image"}));
            var readiness = state.readiness || {};
            var sizes = readiness.guestDownloadBytes && readiness.guestDiskBytes ? " It is " + formatBytes(readiness.guestDownloadBytes) + " to download and takes " + formatBytes(readiness.guestDiskBytes) + " on this PC." : "";
            screen.appendChild(paragraph("The guest image is the Linux machine frostroot builds in." + sizes + " It is checked against the checksum this version of frostroot expects, so a broken or altered download is never used.", "lead"));
            var busy = jobRunning();
            if (busy) {
                screen.appendChild(jobBanner());
            }
            screen.appendChild(actions([button("Download it", {primary: true, big: true, disabled: busy, onClick: function () {
                startJob("/api/jobs/guest-fetch", {});
            }})]));
            screen.appendChild(el("h2", {text: "No internet on this PC?"}));
            screen.appendChild(paragraph("Download the guest image's .img.gz for this version of frostroot from its release page on another computer, bring it over on a USB stick, and choose it here.", "small muted"));
            screen.appendChild(button("Choose the file…", {disabled: busy, onClick: function () {
                pick({title: "Choose the guest image file", lead: "The .img.gz from frostroot's release page. It is checked as it is read.", files: ".img.gz"}).then(function (file) {
                    if (file) {
                        startJob("/api/jobs/guest-fetch", {from: file});
                    }
                });
            }}));
        });
    };

    // ---- Import ----

    screens["import"] = function (params) {
        var current = newRender();
        var dir = params.get("dir") || "";
        Promise.all([api("GET", "/api/form?dir=" + encode(dir)), loadImages(), loadReadiness()]).then(function (answers) {
            if (!current()) {
                return;
            }
            var name = imageName(dir);
            setWhere([imagesCrumb(), imageCrumb(dir), {text: "Import"}]);
            clear(screen);
            showNotice(screen);
            var values = answers[0].ok ? answers[0].body.values || {} : {};
            screen.appendChild(el("h1", {text: "Import " + name + " into WSL"}));
            screen.appendChild(el("p", {className: "lead"}, values.user_name ? ["It appears in WSL under this name, and starts as ", el("b", {text: values.user_name}), "."] : ["It appears in WSL under this name."]));
            var input = el("input", {type: "text", id: "wsl_name", value: name});
            var nameStatus = el("div", {className: "small"});
            screen.appendChild(el("div", {className: "field"}, [el("label", {htmlFor: "wsl_name", text: "Name in WSL"}), input, nameStatus]));
            var installDir = "";
            var whereShown = el("span", {className: "small"});
            function showWhere() {
                whereShown.textContent = installDir || "A new folder named after it, in frostroot's own folder in your user folder.";
            }
            showWhere();
            screen.appendChild(fold("Where its files go", "", [
                paragraph("WSL keeps the Linux files in one folder; it must be new or empty.", "small muted"),
                el("div", {}, [whereShown]),
                actions([
                    button("Choose a folder…", {onClick: function () {
                        pick({title: "Where its files go", lead: "Choose an empty folder. WSL keeps the Linux files there.", folder: true}).then(function (picked) {
                            if (picked) {
                                installDir = picked;
                                showWhere();
                            }
                        });
                    }}),
                    button("Use frostroot's own folder", {onClick: function () {
                        installDir = "";
                        showWhere();
                    }})
                ])
            ]));
            var busy = jobRunning();
            var importButton = button("Import", {primary: true, big: true, disabled: busy, onClick: function () {
                var body = {dir: dir, name: input.value.trim()};
                if (installDir) {
                    body.installDir = installDir;
                }
                startJob("/api/jobs/import", body);
            }});
            screen.appendChild(actions([importButton, button("Not now", {href: "#/image?dir=" + encode(dir)})]));
            screen.appendChild(paragraph("A name WSL already has is refused, and nothing is changed.", "small muted"));
            // checkName asks import's own check whether the name is free,
            // before the button is pressed.
            var checkTimer = null;
            function checkName() {
                var asked = input.value.trim();
                api("GET", "/api/import/name?name=" + encode(asked)).then(function (answer) {
                    if (input.value.trim() !== asked || !document.body.contains(nameStatus)) {
                        return;
                    }
                    clear(nameStatus);
                    var check = answer.ok ? answer.body : {offered: true, free: false, problem: errorOf(answer)};
                    importButton.disabled = busy || !check.free;
                    if (check.free) {
                        return;
                    }
                    nameStatus.appendChild(el("span", {className: "bad-text", text: stripped(check.problem) + " "}));
                    if (check.suggestion) {
                        nameStatus.appendChild(el("span", {}, ["Use ", el("a", {href: "#", text: check.suggestion, onClick: function (event) {
                            event.preventDefault();
                            input.value = check.suggestion;
                            checkName();
                        }}), ", or choose another name."]));
                    }
                });
            }
            input.addEventListener("input", function () {
                if (checkTimer) {
                    window.clearTimeout(checkTimer);
                }
                checkTimer = window.setTimeout(checkName, 300);
            });
            checkName();
        });
    };

    // ---- Quit ----

    function quit() {
        api("POST", "/api/quit", {}).then(function (answer) {
            if (answer.status === 202) {
                state.stopped = true;
                if (state.stream) {
                    state.stream.close();
                }
                setWhere([]);
                setTitle("Stopped");
                clear(screen);
                screen.appendChild(el("h1", {text: "frostroot has stopped"}));
                screen.appendChild(paragraph("You can close this window. Start frostroot again to come back to your images.", "lead"));
                return;
            }
            setNotice("warn", "frostroot is still working.", errorOf(answer));
            render();
        });
    }

    document.addEventListener("DOMContentLoaded", function () {
        screen = document.getElementById("screen");
        where = document.getElementById("where");
        document.getElementById("quit").addEventListener("click", quit);
        window.addEventListener("hashchange", render);
        api("GET", "/api/job").then(function (answer) {
            if (answer.ok && answer.body) {
                adoptJob(answer.body);
            }
            connectEvents();
            render();
        });
    });
}());
