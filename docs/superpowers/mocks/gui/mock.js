// frostroot GUI mocks: the little behaviour the screens need. Nothing here
// fetches anything; every "command" is a timer that walks a list.
(function () {
    "use strict";

    var root = document.documentElement;

    function savedTheme() {
        try {
            return localStorage.getItem("frostroot-mock-theme");
        } catch (e) {
            return null;
        }
    }

    function saveTheme(theme) {
        try {
            localStorage.setItem("frostroot-mock-theme", theme);
        } catch (e) {
            // file:// in some browsers has no storage; the toggle still works per page.
        }
    }

    var initial = savedTheme();
    if (initial === "light" || initial === "dark") {
        root.setAttribute("data-theme", initial);
    }

    function currentTheme() {
        var set = root.getAttribute("data-theme");
        if (set) {
            return set;
        }
        return window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
    }

    // The mock bar: flow name, previous and next screen, theme toggle.
    function buildMockBar() {
        var body = document.body;
        var bar = document.createElement("div");
        bar.className = "mockbar";
        var html = '<a href="index.html">All screens</a>';
        html += '<span class="flow">' + (body.getAttribute("data-flow") || "") + "</span>";
        if (body.getAttribute("data-prev")) {
            html += '<a href="' + body.getAttribute("data-prev") + '">&larr; back</a>';
        }
        if (body.getAttribute("data-next")) {
            html += '<a href="' + body.getAttribute("data-next") + '">next &rarr;</a>';
        }
        html += '<button type="button" data-theme-toggle>Light / dark</button>';
        bar.innerHTML = html;
        body.insertBefore(bar, body.firstChild);
        bar.querySelector("[data-theme-toggle]").addEventListener("click", function () {
            var next = currentTheme() === "dark" ? "light" : "dark";
            root.setAttribute("data-theme", next);
            saveTheme(next);
        });
    }

    // A checklist that runs: each [data-step] spins, walks its substeps,
    // then ticks; a [data-sim-bar] follows; at the end, go to data-sim-next.
    function runChecklist(list) {
        var steps = Array.prototype.slice.call(list.querySelectorAll("[data-step]"));
        var ms = parseInt(list.getAttribute("data-sim-ms") || "900", 10);
        var bar = document.querySelector("[data-sim-bar] > span");
        var label = document.querySelector("[data-sim-label]");
        var units = [];
        steps.forEach(function (step) {
            var subs = Array.prototype.slice.call(step.querySelectorAll(".substeps > li"));
            if (subs.length === 0) {
                units.push({ step: step, sub: null, last: true });
            } else {
                subs.forEach(function (sub, index) {
                    units.push({ step: step, sub: sub, last: index === subs.length - 1 });
                });
            }
        });
        var index = 0;

        function tick() {
            if (list.hasAttribute("data-stopped")) {
                return;
            }
            if (index > 0) {
                var done = units[index - 1];
                if (done.sub) {
                    done.sub.className = "done";
                }
                if (done.last) {
                    done.step.querySelector(".mark").className = "mark ok";
                }
            }
            if (bar) {
                bar.style.width = Math.round((index / units.length) * 100) + "%";
            }
            if (index >= units.length) {
                var next = list.getAttribute("data-sim-next");
                if (next) {
                    setTimeout(function () {
                        window.location.href = next;
                    }, ms);
                }
                return;
            }
            var unit = units[index];
            unit.step.querySelector(".mark").className = "mark run";
            if (unit.sub) {
                unit.sub.className = "now";
            }
            if (label) {
                label.textContent = unit.step.querySelector(".title").textContent;
            }
            index += 1;
            setTimeout(tick, ms);
        }

        tick();
    }

    // A plain progress bar with a "N% of SIZE" label.
    function runBar(element) {
        var span = element.querySelector("span");
        var label = document.querySelector(element.getAttribute("data-bar-label"));
        var total = element.getAttribute("data-bar-total") || "";
        var next = element.getAttribute("data-bar-next");
        var percent = 0;

        function tick() {
            if (element.hasAttribute("data-stopped")) {
                return;
            }
            percent = Math.min(100, percent + 5);
            span.style.width = percent + "%";
            if (label) {
                label.textContent = percent + "% of " + total;
            }
            if (percent < 100) {
                setTimeout(tick, 350);
            } else if (next) {
                setTimeout(function () {
                    window.location.href = next;
                }, 600);
            }
        }

        tick();
    }

    // The question form: the family and the target decide which questions
    // show, as form.FieldsFor decides them.
    function wireForm(form) {
        var family = form.querySelector("[name=distro]");
        var targets = Array.prototype.slice.call(form.querySelectorAll("[name=target]"));
        var ubuntuRelease = form.querySelector("[name=release-ubuntu]");
        var diskNote = form.querySelector("[data-disk-note]");
        var summary = form.querySelector("[data-variant-summary]");

        function chosenTarget() {
            var target = "wsl";
            targets.forEach(function (radio) {
                if (radio.checked) {
                    target = radio.value;
                }
            });
            return target;
        }

        function apply() {
            var familyValue = family ? family.value : "ubuntu";
            var release = familyValue === "fedora" ? "44" : (ubuntuRelease ? ubuntuRelease.value : "26.04");
            var diskBuilt = familyValue === "ubuntu" && (release === "24.04" || release === "26.04");
            targets.forEach(function (radio) {
                if (radio.value === "disk") {
                    radio.disabled = !diskBuilt;
                    if (!diskBuilt && radio.checked) {
                        targets[0].checked = true;
                    }
                }
            });
            if (diskNote) {
                diskNote.classList.toggle("hidden", diskBuilt);
            }
            var target = chosenTarget();
            Array.prototype.slice.call(form.querySelectorAll("[data-only-family]")).forEach(function (element) {
                element.classList.toggle("hidden", element.getAttribute("data-only-family") !== familyValue);
            });
            Array.prototype.slice.call(form.querySelectorAll("[data-only-target]")).forEach(function (element) {
                element.classList.toggle("hidden", element.getAttribute("data-only-target") !== target);
            });
            if (summary) {
                var name = familyValue === "fedora" ? "Fedora 44" : "Ubuntu " + release;
                summary.textContent = name + " · " + (target === "disk" ? "Disk image" : "WSL");
            }
        }

        if (family) {
            family.addEventListener("change", apply);
        }
        if (ubuntuRelease) {
            ubuntuRelease.addEventListener("change", apply);
        }
        targets.forEach(function (radio) {
            radio.addEventListener("change", apply);
        });
        apply();

        // Search fields: Enter adds what was typed as a chip.
        Array.prototype.slice.call(form.querySelectorAll("[data-chip-input]")).forEach(function (input) {
            var chips = document.getElementById(input.getAttribute("data-chip-input"));
            input.addEventListener("keydown", function (event) {
                if (event.key !== "Enter") {
                    return;
                }
                event.preventDefault();
                var text = input.value.trim();
                if (text === "") {
                    return;
                }
                text.split(/[\s,]+/).forEach(function (name) {
                    var chip = document.createElement("span");
                    chip.className = "chip";
                    chip.textContent = name + " ×";
                    chip.title = "Remove";
                    chip.addEventListener("click", function () {
                        chip.remove();
                    });
                    chips.appendChild(chip);
                });
                input.value = "";
            });
        });
        Array.prototype.slice.call(form.querySelectorAll(".chip")).forEach(function (chip) {
            chip.addEventListener("click", function () {
                chip.remove();
            });
        });
    }

    // Buttons that reveal or hide one element: data-show="#id".
    function wireReveal(button) {
        button.addEventListener("click", function (event) {
            event.preventDefault();
            var target = document.querySelector(button.getAttribute("data-show"));
            if (target) {
                target.classList.toggle("hidden");
            }
        });
    }

    // Cancel on a running screen: stop the timers, then go where it says.
    function wireStop(button) {
        button.addEventListener("click", function (event) {
            Array.prototype.slice.call(document.querySelectorAll("[data-sim], [data-bar-total]")).forEach(function (element) {
                element.setAttribute("data-stopped", "");
            });
            var href = button.getAttribute("data-stop");
            if (href) {
                event.preventDefault();
                window.location.href = href;
            }
        });
    }

    document.addEventListener("DOMContentLoaded", function () {
        buildMockBar();
        // A screen reached with ?NAME shows its [data-if-query=NAME] parts.
        Array.prototype.slice.call(document.querySelectorAll("[data-if-query]")).forEach(function (element) {
            var wanted = element.getAttribute("data-if-query");
            element.classList.toggle("hidden", window.location.search.indexOf(wanted) < 0);
        });
        Array.prototype.slice.call(document.querySelectorAll("[data-unless-query]")).forEach(function (element) {
            var unwanted = element.getAttribute("data-unless-query");
            element.classList.toggle("hidden", window.location.search.indexOf(unwanted) >= 0);
        });
        Array.prototype.slice.call(document.querySelectorAll("[data-sim]")).forEach(runChecklist);
        Array.prototype.slice.call(document.querySelectorAll("[data-bar-total]")).forEach(runBar);
        Array.prototype.slice.call(document.querySelectorAll("form[data-questions]")).forEach(wireForm);
        Array.prototype.slice.call(document.querySelectorAll("[data-show]")).forEach(wireReveal);
        Array.prototype.slice.call(document.querySelectorAll("[data-stop]")).forEach(wireStop);
        Array.prototype.slice.call(document.querySelectorAll("form[data-goto]")).forEach(function (form) {
            form.addEventListener("submit", function (event) {
                event.preventDefault();
                window.location.href = form.getAttribute("data-goto");
            });
        });
    });
}());
