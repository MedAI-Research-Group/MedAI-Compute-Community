param([string]$Python = 'python3.12.exe')

$ErrorActionPreference = 'Stop'
$task = 'MedAI-Compute-DeliveryRelay'
$directory = Join-Path $env:LOCALAPPDATA 'MedAI-Compute-Community\DeliveryRelay'
$pythonw = & $Python -I -c "from pathlib import Path; import sys; print(Path(sys.executable).with_name('pythonw.exe'))"
if ($LASTEXITCODE -ne 0 -or -not (Test-Path -LiteralPath $pythonw -PathType Leaf)) {
    throw 'Python 3.12 with pythonw.exe is required.'
}
$user = [Security.Principal.WindowsIdentity]::GetCurrent().Name
$client = Join-Path $directory 'relay_client.py'
$arguments = "-I -B `"$client`""
$existing = Get-ScheduledTask -TaskName $task -TaskPath '\' -ErrorAction SilentlyContinue
if ($existing -and ($existing.Actions.Count -ne 1 -or $existing.Actions[0].Arguments -ne $arguments)) {
    throw "A different task already uses the name $task."
}
New-Item -ItemType Directory -Path $directory -Force | Out-Null
foreach ($name in 'relay_download.py', 'relay_client.py') {
    $source = Join-Path $PSScriptRoot $name
    $destination = Join-Path $directory $name
    Copy-Item -LiteralPath $source -Destination "$destination.new" -Force
    [IO.File]::Move("$destination.new", $destination, $true)
}
$action = New-ScheduledTaskAction -Execute $pythonw -Argument $arguments -WorkingDirectory $directory
$triggers = @(
    New-ScheduledTaskTrigger -AtLogOn -User $user
    New-ScheduledTaskTrigger -Once -At (Get-Date).AddSeconds(15) -RepetitionInterval (New-TimeSpan -Minutes 1)
)
$settings = New-ScheduledTaskSettingsSet -MultipleInstances IgnoreNew -ExecutionTimeLimit (New-TimeSpan -Minutes 5) `
    -StartWhenAvailable -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited
Register-ScheduledTask -TaskPath '\' -TaskName $task -Action $action -Trigger $triggers -Principal $principal `
    -Settings $settings -Description 'Relay verified MedAI release ciphertext to medai-campus over SSH.' -Force |
    Select-Object TaskName, State
