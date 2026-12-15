#!/usr/bin/env python3
"""Drive frostroot gui's pages in a real browser, for scripts/e2e/gui-pages.sh.

usage: gui-pages.py --probe --browser NAME
       gui-pages.py --url URL --lab DIR --home DIR --images DIR --name NAME
                    --release RELEASE --timezone ZONE --tarball FILE
                    [--browser chromium|firefox] [--no-build]
                    [--job-timeout SECONDS]

Opens the address frostroot gui --no-browser printed, with its token, in a
headless Chromium or Firefox that Playwright drives, and goes through the
pages the way a person does: it finds every control by its role and the
text a person reads on it, clicks, types and waits for what the page shows.
It prints one line per check on standard output, "ok WHAT" or
"FAIL WHAT: WHY", which the scenario counts, and "note WHAT" for what it
saw and does not judge. On each failure it saves a screenshot and the
page's text into the lab, fail-NN.png and fail-NN.txt.

With --probe it only starts the browser and closes it: exit 0 when it
starts, 4 with the reason otherwise, which the scenario turns into SKIP.

--no-build leaves out everything that builds: the build, its running
screen and a second page while it runs, vendor, the exact rebuilds, the
changed image, the cancelled build and the certificate, which is copied
into a saved image. What is left is the home screen, the new image form,
a new image in a folder of the person's choice, the narrow window, the
page's own errors and requests, and Quit.

Every wait is for something the page shows or a file it writes, with a
timeout; nothing sleeps. Only the standard library and Playwright.
"""
import argparse
import hashlib
import os
import re
import sys
import urllib.parse

try:
    from playwright.sync_api import Error as PlaywrightError
    from playwright.sync_api import sync_playwright
except ImportError as missing:  # the scenario probes first, and says SKIP
    print(f"playwright is not importable: {missing}", file=sys.stderr)
    sys.exit(4)

SHORT = 60_000  # ms: a screen drawn from the API
STOPPING = 120_000  # ms: a job that is told to stop
MISSING_PACKAGE = "no-such-package-xyz"
SECOND_IMAGE = "e2e-pages-two"
NEW_PLACE = "new-place"
CERTIFICATE = "e2e-ca.pem"
NOT_A_CERTIFICATE = "not-a-cert.pem"
NARROW = 400


class NotReached(Exception):
    """A step stopped where the rest of it, and the steps that need it,
    cannot go on."""


def one_line(text, limit=300):
    """The first line of text, with its whitespace folded, at most limit
    characters: what fits in a check's line."""
    text = " ".join(str(text).split())
    return text if len(text) <= limit else text[: limit - 3] + "..."


def sha256(path):
    digest = hashlib.sha256()
    with open(path, "rb") as file:
        for block in iter(lambda: file.read(1 << 20), b""):
            digest.update(block)
    return digest.hexdigest()


def sha256_or_none(path):
    try:
        return sha256(path)
    except OSError:
        return None


def read_text(path):
    try:
        with open(path, encoding="utf-8", errors="replace") as file:
            return file.read()
    except OSError:
        return ""


class Run:
    """One drive through the pages, and what it has seen."""

    def __init__(self, args, browser):
        self.args = args
        self.browser = browser
        parsed = urllib.parse.urlsplit(args.url)
        self.origin = f"{parsed.scheme}://{parsed.netloc}"
        self.failures = 0
        self.shots = 0
        self.closing = False
        # What the page and the network did, for step 11.
        self.console_errors = []
        self.page_errors = []
        self.failed_requests = []
        self.offsite_requests = []
        self.bad_statuses = []
        self.responses = []
        # Statuses a step provokes on purpose, by path: they are the page's
        # answer to what was done, not a failure of the page.
        self.allowed = {}
        self.context = browser.new_context(viewport={"width": 1280, "height": 900})
        self.page = self.context.new_page()
        self.watch(self.page, "page")

    # ---- Reporting ----

    def check(self, what, held, why=""):
        if held:
            print(f"ok {what}", flush=True)
            return True
        self.failures += 1
        print(f"FAIL {what}" + (f": {one_line(why)}" if why else ""), flush=True)
        self.capture(what)
        return False

    def note(self, text):
        print(f"note {one_line(text, 500)}", flush=True)

    def capture(self, what, page=None):
        """Saves what the page looked like and said, for a failure."""
        page = page or self.page
        self.shots += 1
        stem = os.path.join(self.args.lab, f"fail-{self.shots:02d}")
        try:
            page.screenshot(path=stem + ".png")
        except PlaywrightError:
            pass
        try:
            text = page.inner_text("body", timeout=5_000)
        except PlaywrightError as error:
            text = f"(the page's text could not be read: {one_line(error)})"
        with open(stem + ".txt", "w", encoding="utf-8") as file:
            file.write(f"check: {what}\naddress: {page.url}\n\n{text}\n")

    def visible(self, what, locator, timeout=SHORT, required=False):
        """Checks that locator shows within timeout; with required, a
        failure ends the step."""
        try:
            locator.first.wait_for(state="visible", timeout=timeout)
            return self.check(what, True)
        except PlaywrightError as error:
            self.check(what, False, f"not shown within {timeout // 1000} s: {error}")
            if required:
                raise NotReached(what) from None
            return False

    def gone(self, what, locator):
        count = locator.count()
        return self.check(what, count == 0, f"{count} shown")

    # ---- Watching the page and the network ----

    def watch(self, page, label):
        page.on("console", lambda message: self.on_console(label, message))
        page.on("pageerror", lambda error: self.page_errors.append(f"{label}: {error}"))
        page.on("request", self.on_request)
        page.on("requestfailed", self.on_request_failed)
        page.on("response", self.on_response)

    def path_of(self, url):
        return urllib.parse.urlsplit(url).path

    def on_console(self, label, message):
        if message.type != "error":
            return
        location = message.location or {}
        path = self.path_of(location.get("url", "") or "")
        # A browser logs a response it was given as an error status as a
        # console error, located at the resource: the favicon nobody
        # serves, and the answers a step provoked.
        if path == "/favicon.ico" or path in self.allowed:
            return
        # Firefox says so when a reload cuts the event stream.
        if "/api/events" in message.text and "interrupted" in message.text:
            return
        self.console_errors.append(f"{label}: {message.text}")

    def on_request(self, request):
        parsed = urllib.parse.urlsplit(request.url)
        if parsed.scheme in ("data", "blob", "about"):
            return
        if f"{parsed.scheme}://{parsed.netloc}" != self.origin:
            self.offsite_requests.append(request.url)

    def on_request_failed(self, request):
        if self.closing:
            return
        path = self.path_of(request.url)
        failure = request.failure or ""
        if path == "/favicon.ico":
            return
        # The event stream is cut when the page reloads or goes away; that
        # is the browser ending it, not the server failing it.
        if path == "/api/events" and re.search(r"ABORTED|NS_BINDING_ABORTED|NS_ERROR_NET_INTERRUPT", failure):
            return
        self.failed_requests.append(f"{path}: {failure}")

    def on_response(self, response):
        self.responses.append(response)
        path = self.path_of(response.url)
        status = response.status
        if status >= 400 and path != "/favicon.ico" and status not in self.allowed.get(path, ()):
            self.bad_statuses.append(f"{status} {path}")

    def allow(self, path, status):
        self.allowed.setdefault(path, set()).add(status)

    # ---- Small things a person does ----

    def goto(self, fragment):
        """Opens a screen by its address, as a bookmark would."""
        self.page.goto(self.origin + "/" + fragment)

    def button(self, name, page=None):
        return (page or self.page).get_by_role("button", name=name, exact=True)

    def link(self, name, page=None):
        return (page or self.page).get_by_role("link", name=name, exact=True)

    def heading(self, name, page=None):
        return (page or self.page).get_by_role("heading", name=name, exact=True)

    def text(self, value, page=None):
        return (page or self.page).get_by_text(value, exact=True)

    def image_dir(self, name=None):
        return os.path.join(self.args.images, name or self.args.name)

    def tarball(self):
        return os.path.join(self.image_dir(), self.args.tarball)

    def lock(self):
        return os.path.join(self.image_dir(), "frostroot.lock")

    def recipe(self, directory=None):
        return os.path.join(directory or self.image_dir(), "frostroot.toml")

    def image_address(self, directory=None):
        return "#/image?dir=" + urllib.parse.quote(directory or self.image_dir(), safe="")

    def package_box(self, labels, name):
        """The package's tick box, found by the text of its label: the
        package's name, then what it is for."""
        label = labels.get(name, name)
        short, _, rest = label.partition("  ")
        pattern = "^" + re.escape(short.strip()) + r"\s*" + re.escape(rest.strip()) + "$"
        return self.page.get_by_label(re.compile(pattern))

    def package_labels(self):
        """The labels the form gives Ubuntu's packages, as the page draws
        them; read from the form the page itself loads."""
        form = self.page.evaluate("() => fetch('/api/form', {credentials: 'same-origin'}).then(r => r.json())")
        for field in form.get("fields") or []:
            if field.get("key") == "packages" and "ubuntu" in (field.get("families") or ["ubuntu"]):
                return {option["value"]: option["label"] for option in field.get("options") or []}
        return {}

    def open_folds(self):
        """Opens every fold of the form, as a person who wants to see every
        question clicks each summary. Returns the folds' names."""
        # The form's folds, not the preview of frostroot.toml below them,
        # which is redrawn closed at every check of the answers.
        folds = "ds => ds.filter(d => d.foldName).map(d => ({name: d.foldName, open: d.open}))"
        for fold in self.page.locator("details").evaluate_all(folds):
            self.open_fold(fold["name"])
        return self.page.locator("details").evaluate_all(folds)

    def open_fold(self, name):
        summary = self.page.locator("details > summary").filter(has_text=re.compile("^" + re.escape(name)))
        summary.first.wait_for(state="visible", timeout=SHORT)
        if not summary.first.evaluate("s => s.parentElement.open"):
            summary.first.click()

    def choose_family(self, family):
        """Ticks the distribution's radio button, named by its label; a
        release of that family may carry its name further on."""
        self.page.get_by_role("radio", name=family, exact=True).check()

    def choose_release(self, release):
        radios = self.page.get_by_role("radio", name=re.compile("^" + re.escape(release)))
        if radios.count() > 0:
            radios.first.check()
            return radios.first.is_checked()
        select = self.page.get_by_label("Ubuntu release", exact=True)
        select.select_option(value=release)
        return select.input_value() == release

    def pick(self, title, path, kind):
        """Goes through frostroot's own picker to path, from the home
        folder: its root button, then each folder by name, then the file,
        or "Use this folder"."""
        self.visible(f"the picker opens: {title}", self.heading(title), required=True)
        home = self.args.home.rstrip("/")
        self.button(home).click()
        relative = os.path.relpath(path, home)
        parts = [] if relative == "." else relative.split(os.sep)
        folders = parts if kind == "folder" else parts[:-1]
        for part in folders:
            self.page.get_by_role("button", name=re.compile(r"^folder\s*" + re.escape(part) + "$")).click()
            self.page.get_by_text(os.path.join(home, *folders[: folders.index(part) + 1]), exact=True).wait_for(timeout=SHORT)
        if kind == "folder":
            self.button("Use this folder").click()
        else:
            self.page.get_by_role("button", name=re.compile(r"^file\s*" + re.escape(parts[-1]) + "$")).click()

    def progress_label(self):
        return "() => { const l = document.querySelector('.progress-label span'); const t = l ? l.textContent : ''; return t && t !== 'Starting' ? t : false; }"

    def log_lines(self, at_least):
        return self.page.wait_for_function(
            "n => { const l = document.querySelector('pre.log'); return l && (l.textContent.match(/\\n/g) || []).length >= n; }",
            arg=at_least,
            timeout=self.args.job_timeout * 1000,
        )

    def job_started(self, page=None):
        return (page or self.page).evaluate("() => fetch('/api/job', {credentials: 'same-origin'}).then(r => r.json()).then(j => j && j.started)")

    def wait_done(self, what, banner):
        """Waits for a job's done screen, whose banner says banner; a
        failure screen instead ends the step with what it says."""
        timeout = self.args.job_timeout * 1000
        done = self.text(banner)
        failed = self.page.locator("h1").filter(has_text=re.compile(r"^(The build failed|It did not finish|Remove .*\?|What frostroot said|Build stopped|Stopped|Build it first)$"))
        try:
            done.or_(failed).first.wait_for(state="visible", timeout=timeout)
        except PlaywrightError as error:
            self.check(what, False, f"neither done nor failed within {timeout // 1000} s: {error}")
            raise NotReached(what) from None
        if done.count() == 0:
            self.check(what, False, "the job ended on: " + one_line(self.page.inner_text("#screen")))
            raise NotReached(what)
        self.check(what, True)


def step_home(run):
    """1. Home shows setup as ready on a Linux host."""
    page = run.page
    run.page.goto(run.args.url)
    run.visible("home: Your images is shown after the token is swapped", run.heading("Your images"), required=True)
    run.gone("home: setup is ready on this Linux host (no Get ready to build)", run.heading("Get ready to build"))
    new = run.link("New image")
    classes = new.get_attribute("class") or ""
    run.check("home: New image is the primary button", "primary" in classes, f"its class is {classes!r}")
    run.check("home: the address no longer carries the token", "token=" not in page.url, page.url)


def step_new_form(run):
    """2. The new image form: the ticks, the timezone, the folds, the
    distribution switched and back."""
    page = run.page
    run.link("New image").click()
    run.visible("new image: the form opens", run.heading("New image"), required=True)
    labels = run.package_labels()
    run.check("new image: the form names Ubuntu's packages", bool(labels), "no packages field")
    for name in ("build-essential", "python3", "git"):
        box = run.package_box(labels, name)
        run.check(f"new image: {name} is ticked", box.count() == 1 and box.is_checked(), f"{box.count()} boxes, ticked: {box.count() == 1 and box.is_checked()}")
    zone = page.get_by_label("Timezone", exact=True)
    shown = zone.input_value() if zone.count() == 1 else None
    run.check(f"new image: the timezone is the host's, {run.args.timezone}", shown == run.args.timezone, f"shows {shown!r}")
    page.get_by_label("Image name", exact=True).fill(run.args.name)
    folds = run.open_folds()
    names = [fold["name"] for fold in folds]
    run.note("folds: " + ", ".join(names))
    run.check("new image: every fold opens", folds and all(fold["open"] for fold in folds), f"{folds}")
    if "More" in names:
        run.check("new image: the More fold opens", True)
    else:
        run.note("no More fold: no question of the form lands outside the layout's folds, so the page draws none")
    run.choose_family("Fedora")
    run.visible("new image: Fedora asks the Fedora release", run.text("Fedora release"))
    run.gone("new image: Fedora does not ask the Ubuntu release", run.text("Ubuntu release"))
    run.gone("new image: Fedora does not ask for apt sources", run.text("Third-party apt sources"))
    run.gone("new image: Fedora does not ask for certificate authorities", run.text("Certificate authorities"))
    run.choose_family("Ubuntu")
    run.visible("new image: Ubuntu asks the Ubuntu release again", run.text("Ubuntu release"))
    run.gone("new image: and no Fedora release", run.text("Fedora release"))
    # Its fold, which Fedora does not have, comes back closed: open it as a
    # person would to see the question.
    run.check("new image: and the apt sources question again", run.text("Third-party apt sources").count() == 1)
    run.open_fold("Extra software sources")
    run.visible("new image: in its fold, opened again", run.text("Third-party apt sources"))
    run.check(f"new image: the release can be set back to {run.args.release}", run.choose_release(run.args.release))
    for name in ("build-essential", "python3", "git"):
        box = run.package_box(labels, name)
        run.check(f"new image: {name} is still ticked after the switch back", box.count() == 1 and box.is_checked())
    return labels


def step_build(run, labels):
    """3 and 4. Save and build a small image; the running screen moves; a
    reload shows the same build; a second page is told a job runs."""
    page = run.page
    name = run.args.name
    for package in ("build-essential", "python3"):
        run.package_box(labels, package).uncheck()
    run.check("build: git stays ticked", run.package_box(labels, "git").is_checked())
    run.button("Create and build").click()
    run.visible("build: the running screen opens", run.heading(f"Building {name}"), required=True)
    timeout = run.args.job_timeout * 1000
    run.open_fold("Details")
    try:
        first = page.wait_for_function(run.progress_label(), timeout=timeout).json_value()
        run.check("build: a phase title appears", True)
        run.note(f"first phase title: {first}")
        later = page.wait_for_function(
            "prev => { const l = document.querySelector('.progress-label span'); const t = l ? l.textContent : ''; return t && t !== prev && t !== 'Starting' ? t : false; }",
            arg=first,
            timeout=timeout,
        ).json_value()
        run.check("build: the phase title changes", True)
        run.note(f"then: {later}")
    except PlaywrightError as error:
        run.check("build: a phase title appears and changes", False, error)
    try:
        width = page.locator(".progress > span").evaluate("b => parseFloat(b.style.width || '0')")
        page.wait_for_function(
            "w => { const b = document.querySelector('.progress > span'); return b && parseFloat(b.style.width || '0') > w; }",
            arg=width,
            timeout=timeout,
        )
        run.check("build: the progress bar moves forward", True)
    except PlaywrightError as error:
        run.check("build: the progress bar moves forward", False, error)
    try:
        run.log_lines(3)
        run.check("build: log lines appear under Details", True)
    except PlaywrightError as error:
        run.check("build: log lines appear under Details", False, error)

    started = run.job_started()
    page.reload()
    run.visible("build: after a reload the same running screen is shown", run.heading(f"Building {name}"))
    run.check("build: and it is the same build", run.job_started() == started, f"started {started!r} before the reload")
    try:
        run.open_fold("Details")
        run.log_lines(1)
        run.check("build: the reloaded page shows the build's lines", True)
    except PlaywrightError as error:
        run.check("build: the reloaded page shows the build's lines", False, error)

    second_context = run.browser.new_context(storage_state=run.context.storage_state(), viewport={"width": 1280, "height": 900})
    second = second_context.new_page()
    run.watch(second, "second page")
    try:
        second.goto(run.origin + "/" + run.image_address())
        run.visible("second page: the image says a build is running", run.text(f"A build ({name}) is running.", second))
        build = run.button("Build", second)
        run.check("second page: its Build button is not offered while one runs", build.count() == 1 and build.is_disabled(), f"{build.count()} Build buttons")
        second.goto(run.origin + "/#/new")
        run.visible("second page: New image offers to save now and build after", run.button("Create it", second))
        run.visible("second page: and says the build is running", second.get_by_text(re.compile(r"is running, so this image is only saved now: build it from its page once that is done\.$")))
        run.allow("/api/jobs/build", 409)
        answer = second.evaluate(
            "dir => fetch('/api/jobs/build', {method: 'POST', credentials: 'same-origin', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({dir: dir, offline: false})}).then(r => r.text().then(t => ({status: r.status, text: t})))",
            run.image_dir(),
        )
        run.check("second page: a build it asks for while one runs is refused with 409", answer["status"] == 409, f"{answer}")
        run.check("second page: and told the build is running", "running" in answer["text"], answer["text"])
    finally:
        second_context.close()

    run.wait_done("build: the build finishes", f"{name} is ready.")
    run.visible("build: the done screen names the tarball", run.text(run.args.tarball.rsplit("/", 1)[-1]))
    run.check("build: the tarball is in the image's folder", os.path.isfile(run.tarball()), run.tarball())


def step_offline(run):
    """5. Vendor, then two exact rebuilds of one SHA-256."""
    name = run.args.name
    run.button("Make it rebuildable offline").click()
    run.visible("vendor: its running screen opens", run.heading(f"Making {name} rebuildable offline"), required=True)
    run.wait_done("vendor: finishes", f"{name} can now be rebuilt without the network.")
    lock_before = sha256_or_none(run.lock())
    checksums = []
    for attempt in (1, 2):
        run.link(f"Back to {name}").click()
        run.visible(f"offline {attempt}: the image offers Rebuild exactly", run.button("Rebuild exactly"), required=True)
        run.button("Rebuild exactly").click()
        run.visible(f"offline {attempt}: its running screen opens", run.heading(f"Rebuilding {name} exactly"), required=True)
        run.wait_done(f"offline {attempt}: the exact rebuild finishes", f"{name} is rebuilt, exactly as before.")
        run.visible(f"offline {attempt}: it says the file is the same byte for byte", run.page.get_by_text(re.compile(r"makes this same file, byte for byte\.$")))
        checksums.append(sha256_or_none(run.tarball()))
        run.note(f"offline {attempt}: {checksums[-1]}")
    run.check("offline: the two exact rebuilds are the same SHA-256", checksums[0] is not None and checksums[0] == checksums[1], f"{checksums}")
    run.check("offline: the rebuilds left the lock as it was", lock_before is not None and lock_before == sha256_or_none(run.lock()))


def step_changed(run):
    """6. A package nobody has: changed since built, Build, the failure
    screen, and its button that removes it and builds."""
    page = run.page
    name = run.args.name
    run.link(f"Back to {name}").click()
    run.link("Change…").click()
    run.visible("change: the form opens with the image's answers", run.heading(f"Change {name}"), required=True)
    other = page.get_by_label("Other packages", exact=True)
    other.fill(MISSING_PACKAGE)
    other.press("Enter")
    run.visible("change: the package is added", run.button(f"{MISSING_PACKAGE} ×"))
    run.button("Save").click()
    run.visible("change: the image says it changed since the last build", run.text("Changed since the last build."), required=True)
    run.visible("change: and offers Build", run.button("Build"))
    run.gone("change: not Rebuild exactly", run.button("Rebuild exactly"))
    run.check("change: the recipe names the package", MISSING_PACKAGE in read_text(run.recipe()))
    run.button("Build").click()
    run.visible("change: the build starts", run.heading(f"Building {name}"), required=True)
    run.visible(f"change: the failure screen asks to remove {MISSING_PACKAGE}", run.heading(f"Remove {MISSING_PACKAGE}?"), timeout=run.args.job_timeout * 1000, required=True)
    run.visible("change: and says no repository has it", run.text("The build stopped: a package no repository has."))
    run.visible("change: and names it", run.text(MISSING_PACKAGE))
    run.button("Remove it and build").click()
    run.visible("change: Remove it and build starts a build", run.heading(f"Building {name}"), required=True)
    run.wait_done("change: which succeeds", f"{name} is ready.")
    run.check("change: the recipe no longer names the package", MISSING_PACKAGE not in read_text(run.recipe()) and os.path.isfile(run.recipe()))


def step_cancel(run):
    """7. A build cancelled: stopping, then stopped, and the lock and the
    tarball are the bytes they were."""
    page = run.page
    name = run.args.name
    run.link(name).click()  # the crumb
    run.visible("cancel: the image page", run.heading(name), required=True)
    lock_before, tarball_before = sha256_or_none(run.lock()), sha256_or_none(run.tarball())
    if run.button("Build again").count() > 0:
        run.button("Build again").click()
    else:
        run.link("Update packages and rebuild").click()
    run.visible("cancel: a build starts", run.heading(f"Building {name}"), required=True)
    run.open_fold("Details")
    try:
        run.log_lines(3)
    except PlaywrightError:
        pass  # Cancel is what is tested; the lines are only a sign it is under way
    cancel = run.button("Cancel")
    run.visible("cancel: Cancel is offered", cancel, required=True)
    cancel.click()
    # "Stopping…" lasts as long as the build takes to stop, which may be less
    # than a browser takes to draw it: in Firefox on a hosted runner the page
    # went from the running build to "Build stopped" with the heading never
    # seen. So either is the answer to Cancel, and which it was is noted.
    stopping = run.heading("Stopping…")
    stopped = run.heading("Build stopped")
    run.visible("cancel: the page says it is stopping, or has stopped", stopping.or_(stopped), timeout=STOPPING)
    run.note("cancel: the stopping screen was " + ("seen" if stopping.count() > 0 and stopping.first.is_visible() else "not seen before the build had stopped"))
    run.visible("cancel: then that the build stopped", run.heading("Build stopped"), timeout=run.args.job_timeout * 1000, required=True)
    run.visible("cancel: and that nothing was written", run.page.get_by_text(re.compile(r"^Nothing was written\.")))
    run.check("cancel: the lock is the bytes it was", lock_before is not None and lock_before == sha256_or_none(run.lock()))
    run.check("cancel: the tarball is the bytes it was", tarball_before is not None and tarball_before == sha256_or_none(run.tarball()))


def step_certificate(run):
    """8. A certificate through the picker lands in certs/ as PEM and the
    recipe names it; a file that is no certificate is refused."""
    page = run.page
    name = run.args.name
    run.link(f"Back to {name}").click()
    run.link("Change…").click()
    run.visible("certificate: the form opens", run.heading(f"Change {name}"), required=True)
    run.open_fold("Network")
    run.button("Add a certificate file…").click()
    run.pick("Choose the certificate file", os.path.join(run.args.home, CERTIFICATE), "file")
    copied = page.get_by_text(re.compile(r"Copied as (\S+)\.$"))
    run.visible("certificate: the page says it was copied", copied, required=True)
    path = re.search(r"Copied as (\S+)\.$", copied.first.inner_text().strip()).group(1)
    run.note(f"copied as {path}")
    run.check("certificate: it is copied into the image's certs/", path.startswith("certs/"), path)
    copy = read_text(os.path.join(run.image_dir(), path))
    run.check("certificate: as PEM", copy.startswith("-----BEGIN CERTIFICATE-----"), copy[:60])
    answer = page.get_by_label("Certificate authorities", exact=True).input_value()
    run.check("certificate: the answer names it", path in answer.split(), answer)
    run.button("Save").click()
    run.visible("certificate: saved", run.heading(name), required=True)
    run.check("certificate: the recipe names it", path in read_text(run.recipe()))

    run.link("Change…").click()
    run.visible("certificate: the form opens again", run.heading(f"Change {name}"), required=True)
    run.open_fold("Network")
    run.allow("/api/certificates/add", 422)
    run.button("Add a certificate file…").click()
    run.pick("Choose the certificate file", os.path.join(run.args.home, NOT_A_CERTIFICATE), "file")
    run.visible("certificate: a file that is no certificate is refused in frostroot's words", page.get_by_text(re.compile(r"holds no certificate: it is neither PEM nor DER")))
    run.check("certificate: and nothing of it is copied", not os.path.exists(os.path.join(run.image_dir(), "certs", NOT_A_CERTIFICATE)))
    run.link("Cancel").click()


def step_folder(run):
    """9. A new image in a folder of the person's choice; a folder that
    holds one is offered to open instead."""
    page = run.page
    place = os.path.join(run.args.home, NEW_PLACE)
    run.goto("#/")
    run.visible("folder: home", run.heading("Your images"), required=True)
    run.link("New image").click()
    run.visible("folder: the form opens", run.heading("New image"), required=True)
    page.get_by_label("Image name", exact=True).fill(SECOND_IMAGE)
    run.button("Change…").click()
    run.pick("Where should the image live?", place, "folder")
    run.visible("folder: the form shows the folder chosen", run.text(place))
    run.button("Only save it").click()
    run.visible("folder: the image is saved there and shown", run.heading(SECOND_IMAGE), required=True)
    run.check("folder: its recipe is in the folder chosen", os.path.isfile(run.recipe(place)), run.recipe(place))
    run.link("Images").click()
    run.visible("folder: the image is listed", run.text(SECOND_IMAGE))
    run.link("New image").click()
    run.visible("folder: the form opens again", run.heading("New image"), required=True)
    run.button("Change…").click()
    run.pick("Where should the image live?", place, "folder")
    run.visible("folder: a folder with an image is offered to open instead", run.text("That folder already has an image."), required=True)
    run.button("Open it").click()
    run.visible("folder: Open it shows that image", run.heading(SECOND_IMAGE))
    return place


def step_narrow(run, place):
    """10. At 400 pixels: no horizontal scrollbar, the primary button in
    view."""
    page = run.page
    page.set_viewport_size({"width": NARROW, "height": 800})
    try:
        for screen, fragment, ready, primary in (
            ("home", "#/", run.heading("Your images"), run.link("New image")),
            ("new image", "#/new", run.heading("New image"), run.button("Create and build")),
            ("the image page", run.image_address(place), run.heading(SECOND_IMAGE), run.button("Build")),
        ):
            run.goto(fragment)
            if not run.visible(f"narrow: {screen} is drawn", ready):
                continue
            primary.first.wait_for(state="visible", timeout=SHORT)
            widths = page.evaluate("() => [document.documentElement.scrollWidth, document.documentElement.clientWidth]")
            run.check(f"narrow: {screen} has no horizontal scrollbar", widths[0] <= widths[1], f"scrollWidth {widths[0]}, clientWidth {widths[1]}")
            box = primary.first.bounding_box()
            run.check(f"narrow: {screen}'s primary button is in view", box is not None and box["x"] >= 0 and box["x"] + box["width"] <= NARROW, f"{box}")
    finally:
        page.set_viewport_size({"width": 1280, "height": 900})


def step_clean(run):
    """11. No console error, no failed request, nothing off the origin,
    the policy on every response."""
    run.check("pages: no console error", not run.console_errors, "; ".join(run.console_errors[:5]))
    run.check("pages: no script error", not run.page_errors, "; ".join(run.page_errors[:5]))
    run.check("pages: no failed request", not run.failed_requests, "; ".join(run.failed_requests[:5]))
    run.check("pages: no error status but those provoked", not run.bad_statuses, "; ".join(run.bad_statuses[:5]))
    run.check("pages: no request left the origin", not run.offsite_requests, "; ".join(run.offsite_requests[:5]))
    missing = []
    for response in run.responses:
        if not response.url.startswith(run.origin):
            continue
        try:
            headers = response.all_headers()
        except PlaywrightError:
            headers = response.headers
        if "content-security-policy" not in headers:
            missing.append(f"{response.status} {run.path_of(response.url)}")
    run.note(f"{len(run.responses)} responses seen")
    run.check("pages: every response carried the Content-Security-Policy header", run.responses and not missing, "; ".join(missing[:5]) or "no response seen")


def step_quit(run):
    """12. Quit from the page."""
    run.goto("#/")
    run.visible("quit: home", run.heading("Your images"))
    run.button("Quit").click()
    run.visible("quit: the page says frostroot has stopped", run.heading("frostroot has stopped"))


def drive(args, playwright):
    browser = getattr(playwright, args.browser).launch()
    run = Run(args, browser)
    try:
        if args.no_build:
            run.note("a reduced run: E2E_GUI_PAGES_NO_BUILD=1 leaves out the build, vendor, the exact rebuilds, the changed image, the cancelled build and the certificate")
        labels = {}
        chain = [("home", lambda: step_home(run))]
        chain.append(("new image", lambda: labels.update(step_new_form(run))))
        if not args.no_build:
            chain += [
                ("build", lambda: step_build(run, labels)),
                ("offline", lambda: step_offline(run)),
                ("changed", lambda: step_changed(run)),
                ("cancel", lambda: step_cancel(run)),
                ("certificate", lambda: step_certificate(run)),
            ]
        # Each step of the chain needs the one before it: once one stops,
        # the rest are failures, never passes nobody saw.
        stopped = None
        for name, step in chain:
            if stopped:
                run.check(f"{name}: not reached", False, f"the {stopped} step stopped before it")
                continue
            try:
                step()
            except NotReached as reason:
                stopped = name
                run.note(f"the {name} step stopped at: {reason}")
            except PlaywrightError as error:
                stopped = name
                run.check(f"{name}: the step ran to its end", False, error)
        place = None
        try:
            place = step_folder(run)
        except (NotReached, PlaywrightError) as error:
            run.check("folder: the step ran to its end", False, error)
        if place:
            try:
                step_narrow(run, place)
            except PlaywrightError as error:
                run.check("narrow: the step ran to its end", False, error)
        else:
            run.check("narrow: not reached", False, "the folder step made no second image to show")
        step_clean(run)
        try:
            step_quit(run)
        except PlaywrightError as error:
            run.check("quit: the step ran to its end", False, error)
    finally:
        run.closing = True
        browser.close()
    return run.failures


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n", 1)[0])
    parser.add_argument("--probe", action="store_true")
    parser.add_argument("--browser", default="chromium", choices=("chromium", "firefox"))
    parser.add_argument("--url")
    parser.add_argument("--lab")
    parser.add_argument("--home")
    parser.add_argument("--images")
    parser.add_argument("--name", default="e2e-pages")
    parser.add_argument("--release", default="24.04")
    parser.add_argument("--timezone")
    parser.add_argument("--tarball")
    parser.add_argument("--no-build", action="store_true")
    parser.add_argument("--job-timeout", type=int, default=3600)
    args = parser.parse_args()
    with sync_playwright() as playwright:
        if args.probe:
            try:
                getattr(playwright, args.browser).launch().close()
            except PlaywrightError as error:
                print(one_line(error), file=sys.stderr)
                return 4
            return 0
        for option in ("url", "lab", "home", "images", "timezone", "tarball"):
            if not getattr(args, option):
                parser.error(f"--{option.replace('_', '-')} is needed")
        failures = drive(args, playwright)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
