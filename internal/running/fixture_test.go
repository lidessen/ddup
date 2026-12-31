package running

const fixtureLSAppInfo = ` 1) "Finder" ASN:0x0-0x1001: 
    bundleID="com.apple.finder"
    bundle path="/System/Library/CoreServices/Finder.app"
    executable path="/System/Library/CoreServices/Finder.app/Contents/MacOS/Finder"
    pid = 500 token=[sess=100 pid=500] type="Foreground" flavor=3 Version="1" fileType="FNDR"
    coalition: 404
    parentASN="loginwindow" ASN:0x0-0x2002: 
 2) "Dock" ASN:0x0-0x2002: 
    bundleID="com.apple.dock"
    bundle path="/System/Library/CoreServices/Dock.app"
    executable path="/System/Library/CoreServices/Dock.app/Contents/MacOS/Dock"
    pid = 892 token=[sess=100 pid=892] type="UIElement" flavor=4 Version="1" fileType="APPL"
    coalition: 919  { 892 929 930 }
 3) "Terminal" ASN:0x0-0x3003: 
    bundleID="com.apple.Terminal"
    bundle path="/Applications/Utilities/Terminal.app"
    executable path="/Applications/Utilities/Terminal.app/Contents/MacOS/Terminal"
    pid = 2000 token=[sess=100 pid=2000] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 2000  { 2000 2001 2100 2200 }
 4) "Test App" ASN:0x0-0x4004: 
    bundleID="local.test.app"
    bundle path="/Applications/Test.app"
    executable path="/Applications/Test.app/Contents/MacOS/Test"
    pid = 2200 token=[sess=100 pid=2200] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 2000  { 2000 2001 2100 2200 }
 5) "HiddenApp" ASN:0x0-0x5005: (hidden) 
    bundleID="dev.hidden.app"
    bundle path="/Applications/Hidden.app"
    executable path="/Applications/Hidden.app/Contents/MacOS/Hidden"
    pid = 2300 token=[sess=100 pid=2300] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 2350  { 2300 2305 }
 6) "Calculator" ASN:0x0-0x6006: (in front) 
    bundleID="com.apple.calculator"
    bundle path="/System/Applications/Calculator.app"
    executable path="/System/Applications/Calculator.app/Contents/MacOS/Calculator"
    pid = 710 token=[sess=100 pid=710] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 710
 7) "MultiApp" ASN:0x0-0x7007: 
    bundleID="com.example.multi"
    bundle path="/Applications/Multi.app"
    executable path="/Applications/Multi.app/Contents/MacOS/Multi"
    pid = 2500 token=[sess=100 pid=2500] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 2500
 8) "MultiApp" ASN:0x0-0x8008: 
    bundleID="com.example.multi"
    bundle path="/Applications/Multi.app"
    executable path="/Applications/Multi.app/Contents/MacOS/Multi"
    pid = 2501 token=[sess=100 pid=2501] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 2501
 9) "My Tool" ASN:0x0-0x9009: 
    bundleID=[ NULL ] 
    bundle path=[ NULL ] 
    executable path="/opt/tools/My Tool"
    pid = 2410 token=[sess=100 pid=2410] type="Foreground" flavor=3 Version=[ NULL ]  fileType="????"
    coalition: 2410  { 2410 }
10) "bare-modifier-monitor" ASN:0x0-0xa00a: 
    bundleID=[ NULL ] 
    bundle path="/Applications/ChatGPT.app/Contents/Resources/native/bare-modifier-monitor"
    executable path="/Applications/ChatGPT.app/Contents/Resources/native/bare-modifier-monitor"
    pid = 2400 token=[sess=100 pid=2400] type="BackgroundOnly" flavor=3 Version=[ NULL ]  fileType="????"
    coalition: 1242
11) "Safari" ASN:0x0-0xb00b: 
    bundleID="com.apple.Safari"
    bundle path="/Applications/Safari.app"
    executable path="/Applications/Safari.app/Contents/MacOS/Safari"
    pid = 700 token=[sess=100 pid=700] type="Foreground" flavor=3 Version="1" fileType="APPL"
    coalition: 913  { 700 701 }    relatedCoalitionIDs: ( 883)
12) "NonRunningUI" ASN:0x0-0xc00c: 
    bundleID="com.example.nonrunning"
    bundle path="/Applications/NonRunning.app"
    executable path="/Applications/NonRunning.app/Contents/MacOS/NonRunning"
    type="UIElement" flavor=3 Version="1" fileType="APPL"
    coalition: 999
`

const fixturePS = `500 1 0.5 50000 /System/Library/CoreServices/Finder.app/Contents/MacOS/Finder
892 1 0.1 10000 /System/Library/CoreServices/Dock.app/Contents/MacOS/Dock
2000 1 1.0 100000 /Applications/Utilities/Terminal.app/Contents/MacOS/Terminal
2001 2000 0.2 10000 /bin/zsh
2100 2001 0.1 5000 /usr/local/bin/ddup
2200 2001 2.0 50000 /Applications/Test.app/Contents/MacOS/Test
2300 1 0.3 30000 /Applications/Hidden.app/Contents/MacOS/Hidden
2305 2300 0.1 5000 /Applications/Hidden.app/Contents/MacOS/Hidden Helper
710 1 0.1 20000 /System/Applications/Calculator.app/Contents/MacOS/Calculator
2500 1 0.5 40000 /Applications/Multi.app/Contents/MacOS/Multi
2501 1 0.5 40000 /Applications/Multi.app/Contents/MacOS/Multi
2410 1 0.2 15000 /opt/tools/My Tool
2400 1 0.0 8000 /Applications/ChatGPT.app/Contents/Resources/native/bare-modifier-monitor
700 1 1.5 150000 /Applications/Safari.app/Contents/MacOS/Safari
701 700 0.4 20000 /Applications/Safari.app/Contents/PlugIns/WebKit Helper
1 0 0.0 100 /sbin/launchd
`
