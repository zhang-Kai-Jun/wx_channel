$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes, WindowsBase, System.Drawing, Accessibility
$source = Get-Content -Raw -Encoding UTF8 -LiteralPath (Join-Path $PSScriptRoot '../SphSearch.cs')
$references = @(
    [System.Windows.Automation.AutomationElement].Assembly.Location,
    [System.Windows.Automation.ControlType].Assembly.Location,
    [System.Windows.Rect].Assembly.Location,
    [System.Drawing.Bitmap].Assembly.Location,
    [Accessibility.IAccessible].Assembly.Location
)
Add-Type -TypeDefinition $source -ReferencedAssemblies $references
$policy = [SphSearch].GetNestedType('CompactAddressBar', [Reflection.BindingFlags]::NonPublic)
if ($null -eq $policy) { throw 'Compact address-bar fallback is missing' }
$script:checks = 0
function Assert-Equal($expected, $actual, [string]$name) {
    if ($expected -ne $actual) { throw "$name expected $expected, got $actual" }
    $script:checks++
    Write-Host "PASS $name"
}
function Test-Candidate($bar, $edit, $window, $states = @($true,$false,$true,$true,$false,$false)) {
    return $policy.GetMethod('IsCandidate').Invoke($null, [object[]](@($bar,$edit,$window) + $states))
}

$window = [System.Windows.Rect]::new(73,120,920,890)
$bar = [System.Windows.Rect]::new(402,125,32,33)
$edit = [System.Windows.Rect]::new(433,130,280,23)
Assert-Equal $true (Test-Candidate $bar $edit $window) 'existing collapsed window with external edit bounds'
Assert-Equal $true (Test-Candidate ([System.Windows.Rect]::new(955,97,32,33)) ([System.Windows.Rect]::Empty) ([System.Windows.Rect]::new(626,92,920,890))) 'newly awakened window with Empty edit bounds'
Assert-Equal $true (Test-Candidate ([System.Windows.Rect]::new(1177,97,32,33)) ([System.Windows.Rect]::Empty) ([System.Windows.Rect]::new(848,92,920,890))) 'full-chain remote demo collapsed layout'
Assert-Equal $false (Test-Candidate ([System.Windows.Rect]::new(1019,90,316,33)) ([System.Windows.Rect]::new(1050,95,280,23)) ([System.Windows.Rect]::new(700,85,1000,890)) @($true,$false,$true,$true,$false,$true)) 'expanded input is not clicked again'
foreach ($index in 0..5) {
    $states = @($true,$false,$true,$true,$false,$false)
    $states[$index] = -not $states[$index]
    Assert-Equal $false (Test-Candidate $bar $edit $window $states) "invalid control state $index"
    Assert-Equal $false (Test-Candidate $bar ([System.Windows.Rect]::Empty) $window $states) "Empty edit still requires valid control state $index"
}
foreach ($invalid in @(
    [System.Windows.Rect]::Empty,
    [System.Windows.Rect]::new(402,125,0,33),
    [System.Windows.Rect]::new(402,125,15,33),
    [System.Windows.Rect]::new(402,125,129,33),
    [System.Windows.Rect]::new(402,125,32,15),
    [System.Windows.Rect]::new(402,125,32,129),
    [System.Windows.Rect]::new(402,300,32,33),
    [System.Windows.Rect]::new(-100,125,32,33)
)) { Assert-Equal $false (Test-Candidate $invalid ([System.Windows.Rect]::Empty) $window) "invalid container $invalid" }
Assert-Equal $false (Test-Candidate $bar ([System.Windows.Rect]::new(405,130,20,20)) $window) 'edit already inside container'
Assert-Equal $false (Test-Candidate $bar ([System.Windows.Rect]::new(0,0,0,0)) $window) 'zero-sized non-Empty edit bounds'
Assert-Equal $false (Test-Candidate $bar $edit ([System.Windows.Rect]::Empty)) 'missing window bounds'
foreach ($scale in @(1.0,1.25,1.5,2.0,2.5)) {
    foreach ($offset in @(0,-1600,1800)) {
        $scaledBar = [System.Windows.Rect]::new($offset+402*$scale,125*$scale,32*$scale,33*$scale)
        $scaledEdit = [System.Windows.Rect]::new($offset+433*$scale,130*$scale,280*$scale,23*$scale)
        $scaledWindow = [System.Windows.Rect]::new($offset+73*$scale,120*$scale,920*$scale,890*$scale)
        Assert-Equal $true (Test-Candidate $scaledBar $scaledEdit $scaledWindow) "DPI $scale screen offset $offset"
        Assert-Equal $true (Test-Candidate $scaledBar ([System.Windows.Rect]::Empty) $scaledWindow) "Empty edit DPI $scale screen offset $offset"
    }
}
foreach ($case in @(
    @(0,0,1,1,$true), @(1,0,1,1,$false), @(2,0,1,1,$false),
    @(0,1,1,1,$false), @(0,2,1,1,$false), @(0,0,0,1,$false),
    @(0,0,2,1,$false), @(0,0,1,2,$false)
)) {
    $actual = $policy.GetMethod('CanUseFallback').Invoke($null,[object[]]$case[0..3])
    Assert-Equal $case[4] $actual ("fallback priority and uniqueness: " + ($case[0..3] -join ','))
}
Assert-Equal $false ($policy.GetMethod('TryClick').Invoke($null,[object[]]@([IntPtr]::Zero,$null))) 'invalid target sends no messages'
$match = [SphSearch].GetMethod('ValueMatchesTarget',[Reflection.BindingFlags]'Static,NonPublic')
$target = 'https://channels.weixin.qq.com/web/pages/s?q=sph_search_demo'
foreach ($case in @(
    @($target,$true), @('channels.weixin.qq.com/web/pages/s?q=sph_search_demo',$true),
    @('https://channels.weixin.qq.com/web/pages/s?q=other',$false), @('',$false)
)) { Assert-Equal $case[1] ($match.Invoke($null,[object[]]@($case[0],$target))) ("URL readback: " + $case[0]) }

function Get-SourceBlock([string]$code, [string]$marker) {
    $start = $code.IndexOf($marker,[StringComparison]::Ordinal)
    if ($start -lt 0) { throw "Missing source block: $marker" }
    $brace = $code.IndexOf('{',$start); $depth = 0
    for ($i=$brace; $i -lt $code.Length; $i++) {
        if ($code[$i] -eq '{') { $depth++ }
        if ($code[$i] -eq '}') { $depth--; if ($depth -eq 0) { return $code.Substring($start,$i-$start+1) } }
    }
    throw "Unclosed source block: $marker"
}
$baselineLines = & git -C (Join-Path $PSScriptRoot '../..') show HEAD:sph_search/SphSearch.cs
if ($LASTEXITCODE -ne 0) { throw 'Cannot read baseline source' }
$baseline = ($baselineLines -join "`n").Replace("`r`n","`n")
$current = $source.Replace("`r`n","`n")
foreach ($marker in @(
    'static List<IntPtr> SnapshotVideoWindows(', 'static bool IsVideoWindow(',
    'static IntPtr SelectVideoWindow(', 'static void LaunchProtocolSilent(',
    'static void CollectMsaaAddressControls(', 'static void ScanMsaaAddressBar(',
    'static class SearchIcon {', 'static void ScanTopBarOnce(',
    'static OmniboxInfo WaitForOmnibox(', 'static bool FocusOmnibox(',
    'static bool TrySubmitUrl(', 'static bool ValueMatchesTarget('
)) { Assert-Equal (Get-SourceBlock $baseline $marker) (Get-SourceBlock $current $marker) "legacy block unchanged: $marker" }
Write-Host "PASS $script:checks checks; full production C# compiled in memory; no desktop messages or URL submission performed"
