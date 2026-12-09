# windows-window's driver. It starts frostroot.exe as a double-click does,
# finds its window, drives it through Windows UI Automation, and writes what
# it finds, one "key=value" a line, to E2E_WW_FACTS. Every control's kind,
# class and name on each screen go to E2E_WW_DIR\controls-*.txt, for
# whoever reads a failure.
#
# windows-window.sh reads this file and runs its text, so that no execution
# policy stands in the way. What it needs comes in E2E_WW_* variables:
# EXE, APPDATA, DIR, FACTS, IMAGE, RECIPE (where the image's frostroot.toml
# is written), SHARED (a folder to make an image in and open), and UIA, the
# C# beside this file.
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
Add-Type -Path $env:E2E_WW_UIA
$uia = [Frostroot.E2E.Uia]
$facts = $env:E2E_WW_FACTS

function Fact($name, $value) {
    Add-Content -Path $facts -Value ("$name=$value") -Encoding UTF8
}

# Explorer starts a program with ShellExecute, and so does Start-Process
# without -NoNewWindow: Windows makes the program a console of its own.
function Start-AsDoubleClick {
    $env:LOCALAPPDATA = $env:E2E_WW_APPDATA
    Remove-Item Env:FROSTROOT_DOUBLE_CLICK -ErrorAction SilentlyContinue
    Remove-Item Env:FROSTROOT_WINDOW_DEMO -ErrorAction SilentlyContinue
    Start-Process -FilePath $env:E2E_WW_EXE -WorkingDirectory $env:E2E_WW_DIR -PassThru
}

function Wait-Until($seconds, $test) {
    for ($i = 0; $i -lt $seconds * 5; $i++) {
        $found = & $test
        if ($found) { return $found }
        Start-Sleep -Milliseconds 200
    }
    return $null
}

function Dump($window, $name) {
    $uia::Controls($window) | ForEach-Object { $_.Kind + "`t" + $_.Class + "`t" + $_.Name } |
        Set-Content -Path (Join-Path $env:E2E_WW_DIR "controls-$name.txt") -Encoding UTF8
}

# Find-Control returns the first control of a kind whose name is like a
# pattern, as a person looks for "the button that says New image".
function Find-Control($window, $kind, $like) {
    $uia::Controls($window) | Where-Object { $_.Kind -eq $kind -and $_.Name -like $like } | Select-Object -First 1
}

function Says($window, $like) {
    [bool]($uia::Controls($window) | Where-Object { $_.Name -like $like } | Select-Object -First 1)
}

function Press($window, $like) {
    $button = Find-Control $window "Button" $like
    if (-not $button) { Fact "missing-button" $like; return $false }
    $button.Press()
    return $true
}

$process = Start-AsDoubleClick
Fact "pid" $process.Id
$window = Wait-Until 60 { $uia::WindowsOf($process.Id, "frostroot.window.") | Select-Object -First 1 }
if (-not $window) {
    Fact "window" "none"
    if (-not $process.HasExited) { $process.Kill() }
    exit 0
}
Fact "window" "found"
$itself = $uia::Window($window)
Fact "class" $itself.Class
Fact "kind" $itself.Kind
Fact "title" $itself.Name

# Home: the list, and what this PC lacks.
$ready = Wait-Until 60 { Says $window "Get ready to build" }
Dump $window "home"
Fact "home-says-your-images" (Says $window "Your images")
Fact "home-says-get-ready" ([bool]$ready)
Fact "home-has-list" ([bool](Find-Control $window "List" "*"))
Fact "home-has-no-images" (Says $window "No images yet*")
Fact "home-open-folder-button" ([bool](Find-Control $window "Button" "Open an image folder*"))
$conhosts = @(Get-CimInstance Win32_Process -Filter ("ParentProcessId=" + $process.Id) | Where-Object { $_.Name -eq "conhost.exe" })
Fact "conhosts" $conhosts.Count
Fact "gui-json" (Test-Path (Join-Path $env:E2E_WW_APPDATA "frostroot\gui.json"))

# A second double-click: no second window, exit 0.
$second = Start-AsDoubleClick
$exited = $second.WaitForExit(30000)
Fact "second-exited" $exited
if ($exited) { Fact "second-exit-code" $second.ExitCode } else { $second.Kill() }
Fact "second-windows" @($uia::WindowsOf($second.Id, "frostroot.window.")).Count
Fact "first-windows" @($uia::WindowsOf($process.Id, "frostroot.window.")).Count

# A new image, named through the field UI Automation calls "Image name".
Fact "pressed-new-image" (Press $window "New image*")
$field = Wait-Until 30 { Find-Control $window "Edit" "Image name" }
Dump $window "new"
Fact "form-name-field" ([bool]$field)
Fact "form-title" ($uia::Window($window)).Name
Fact "form-tab-packages" ([bool](Find-Control $window "TabItem" "Packages"))
Fact "form-create-button" ([bool](Find-Control $window "Button" "Create and build"))
if ($field) {
    $field.SetValue($env:E2E_WW_IMAGE)
    Fact "pressed-save" (Press $window "Only save it")
    $saved = Wait-Until 60 { Says $window "Not built yet." }
    Dump $window "saved"
    Fact "saved-says-not-built" ([bool]$saved)
    Fact "saved-lists-image" ([bool](Find-Control $window "ListItem" $env:E2E_WW_IMAGE))
    Fact "saved-build-button" ([bool](Find-Control $window "Button" "Build"))
}

# An image folder from elsewhere, opened through Windows' own folder
# dialog: a copy of the image just saved, under another name. In the
# dialog, the field for the folder's name and the button that takes it have
# had the same numbers since Windows Vista, whatever language Windows
# speaks: 1152 and 1.
if ($field -and (Test-Path $env:E2E_WW_RECIPE)) {
    $shared = $env:E2E_WW_SHARED
    New-Item -ItemType Directory -Force $shared | Out-Null
    $text = [IO.File]::ReadAllText($env:E2E_WW_RECIPE).Replace($env:E2E_WW_IMAGE, "e2e-shared")
    [IO.File]::WriteAllText((Join-Path $shared "frostroot.toml"), $text)
    Fact "pressed-open-folder" (Press $window "Open an image folder*")
    $dialog = Wait-Until 30 { $uia::WindowsOf($process.Id, "#32770") | Select-Object -First 1 }
    Fact "dialog" ([bool]$dialog)
    if ($dialog) {
        Fact "dialog-title" ($uia::Window($dialog)).Name
        $folderName = Wait-Until 30 { $uia::Controls($dialog) | Where-Object { $_.Kind -eq "Edit" -and $_.Id -eq "1152" } | Select-Object -First 1 }
        Fact "dialog-folder-field" ([bool]$folderName)
        if ($folderName) {
            $folderName.SetValue($shared)
            ($uia::Controls($dialog) | Where-Object { $_.Kind -eq "Button" -and $_.Id -eq "1" } | Select-Object -First 1).Press()
            $opened = Wait-Until 30 { Find-Control $window "ListItem" "e2e-shared" }
            Dump $window "opened"
            Fact "opened-lists-image" ([bool]$opened)
        }
        $gone = Wait-Until 10 { @($uia::WindowsOf($process.Id, "#32770")).Count -eq 0 }
        Fact "dialog-closed" ([bool]$gone)
    }
}

# Quit, with the window's own Close.
$uia::Window($window).Close()
$closed = $process.WaitForExit(30000)
Fact "closed" $closed
if ($closed) { Fact "exit-code" $process.ExitCode } else { $process.Kill() }
