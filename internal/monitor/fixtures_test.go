package monitor

// Fixtures captured from macOS (or realistic variants of the exact formats)
// so parser tests exercise the real zero-root output shapes.

const fixtureVMStat = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                                    83926.
Pages active:                                 399974.
Pages inactive:                               395063.
Pages speculative:                              3859.
Pages throttled:                                   0.
Pages wired down:                             205200.
Pages purgeable:                                2858.
"Translation faults":                     9505136465.
Pages copy-on-write:                      1749345175.
Pages zero filled:                        2086696330.
Pages reactivated:                         106498769.
Pages purged:                                4123749.
File-backed pages:                            333956.
Anonymous pages:                              464940.
Pages stored in compressor:                   963639.
Pages occupied by compressor:                 447253.
Decompressions:                             58415669.
Compressions:                               59524866.
Pageins:                                    95880484.
Pageouts:                                    1162221.
Swapins:                                       37546.
Swapouts:                                     179224.
Pages tagged:                                 146226.
Pages tagged resident:                         86284.
Pages tagged compressed:                       59942.
`

const fixtureNetstatIB = `Name       Mtu   Network       Address            Ipkts Ierrs     Ibytes    Opkts Oerrs     Obytes  Coll
lo0        16384 <Link#1>                      42374149     0 80048382910 42374149     0 80048382910     0
lo0        16384 127           127.0.0.1       42374149     - 80048382910 42374149     - 80048382910     -
lo0        16384 ::1/128     ::1               42374149     - 80048382910 42374149     - 80048382910     -
gif0*      1280  <Link#2>                             0     0          0        0     0          0     0
stf0*      1280  <Link#3>                             0     0          0        0     0          0     0
anpi0      1500  <Link#4>    02:00:00:00:00:00        0     0          0        0     0          0     0
en0        1500  <Link#7>    02:00:00:00:00:00 18921052     0 10088407766 29043053     0 20298859451     0
en0        1500  192.168.50    192.168.50.55   18921052     - 10088407766 29043053     - 20298859451     -
en0        1500  fe80::837:1 fe80:7::837:1c89: 18921052     - 10088407766 29043053     - 20298859451     -
en4        1500  <Link#8>    02:00:00:00:00:00        0     0          0        0     0          0     0
en9*       1500  <Link#16>   02:00:00:00:00:00        6     0       1028       17     0       2436     0
bridge0    1500  <Link#17>   02:00:00:00:00:00        0     0          0        0     0          0     0
utun4      1280  <Link#26>                       650056     0   59685389  1206415     0 1095795956     0
utun4      1280  100.93.25.48/ 100.93.25.48      650056     -   59685389  1206415     - 1095795956     -
en1        1500  <Link#19>   02:00:00:00:00:00   528008     0  171527999    73183     0   12739918     0
en1        1500  192.168.50    192.168.50.53     528008     -  171527999    73183     -   12739918     -
awdl0      1500  <Link#20>   02:00:00:00:00:00     6976     0    1570027     5415     0    1221787     0
`

const fixtureNetstatRoutes = `Routing tables

Internet:
Destination        Gateway            Flags               Netif Expire
default            link#31            UCSg                utun6
default            192.168.50.1       UGScIg                en0
default            192.168.50.1       UGScIg                en1
default            link#26            UCSIg               utun4
default            link#30            UCSIg           bridge100      !
100.64/10          link#26            UCS                 utun4
100.93.25.48       100.93.25.48       UH                  utun4
`

const fixtureHardwarePorts = `
Hardware Port: Ethernet
Device: en0
Ethernet Address: c8:80:6d:3b:ab:8f

Hardware Port: Ethernet Adapter (en4)
Device: en4
Ethernet Address: 02:ed:a1:29:09:d8

Hardware Port: Thunderbolt Bridge
Device: bridge0
Ethernet Address: 02:00:00:00:00:00

Hardware Port: Wi-Fi
Device: en1
Ethernet Address: c8:80:6d:44:8f:3c

Hardware Port: Thunderbolt 1
Device: en2
Ethernet Address: 36:8c:f3:de:9e:80

Hardware Port: iPhone USB
Device: en9
Ethernet Address: 92:5f:7a:2f:0c:57
`

const fixturePS = `    1   0.0  12345   0:01.23 /sbin/launchd
  496  12.5 204800   0:05.50 /Applications/Visual Studio Code.app/Contents/MacOS/Electron
  512   3.2  65536   1:02:03 python3
  777   0.0   1024 2-03:04:05 /opt/helper daemon
  999  bad   1000   0:01.00 broken-row
  321   1.5  32768   0:00.00
`

const fixtureIORegGPU = `+-o AGXAcceleratorG18G  <class AGXAcceleratorG18G, id 0x100000439, registered, matched, active, busy 0 (359 ms), retain 88>
    {
      "SchedulerState" = {"Stamps"=(),"BusyWorkQueues"=()}
      "vendor-id" = <6b100000>
      "PerformanceStatistics" = {"In use system memory (driver)"=0,"Alloc system memory"=2193080320,"Tiler Utilization %"=9,"recoveryCount"=0,"lastRecoveryTime"=0,"Renderer Utilization %"=17,"TiledSceneBytes"=2097152,"Device Utilization %"=27,"SplitSceneCount"=0,"Allocated PB Size"=88604672,"In use system memory"=91144192}
      "model" = "Apple M6"
      "IOClass" = "AGXAcceleratorG18G"
      "gpu-core-count" = 12
    }
`

const fixtureIORegGPUNoStats = `+-o AGXAcceleratorG18G  <class AGXAcceleratorG18G, id 0x100000439, registered, matched, active>
    {
      "model" = "Apple M6"
      "IOClass" = "AGXAcceleratorG18G"
    }
`

const fixturePMSetTherm = `Note: No thermal warning level has been recorded
Note: No performance warning level has been recorded
Note: No CPU power status has been recorded
`

const fixturePMSetThermLimited = `Note: No performance warning level has been recorded
Thermal warning level = 1
CPU_Speed_Limit = 70
CPU_Scheduler_Limit = 100
CPU_Available_CPUs = 8
`

const fixtureIORegThermal = `+-o AppleSMCKeysEndpoint  <class AppleSMCKeysEndpoint, id 0x10000055f, registered>
    {
      "IOClass" = "AppleSMCKeysEndpoint"
      "CPU Temperature" = 45.5
      "Fan RPM" = 1800
    }
`

const fixtureBluetoothJSON = `{
  "SPBluetoothDataType" : [
    {
      "controller_properties" : {
        "controller_address" : "C8:80:6D:3D:CD:37",
        "controller_chipset" : "Apple N1",
        "controller_discoverable" : "attrib_off",
        "controller_state" : "attrib_on",
        "controller_transport" : "PCIe",
        "controller_vendorID" : "0x004C (Apple)"
      },
      "device_connected" : [
        {
          "AirPods Pro" : {
            "device_address" : "A1:B2:C3:D4:E5:F6",
            "device_batteryLevelCase" : "100%",
            "device_batteryLevelLeft" : "85%",
            "device_batteryLevelRight" : "80%",
            "device_firmwareVersion" : "6A321",
            "device_minorType" : "Headphones",
            "device_vendorID" : "0x004C"
          }
        },
        {
          "Magic Mouse" : {
            "device_address" : "11:22:33:44:55:66",
            "device_batteryLevel" : "64%",
            "device_minorType" : "Mouse"
          }
        },
        {
          "Lumia 1520" : {
            "device_address" : "64:31:35:20:68:04",
            "device_rssi" : "-53",
            "device_services" : "0x400000 < BLE >"
          }
        }
      ],
      "device_not_connected" : [
        {
          "Crisp Keyboard" : {
            "device_address" : "22:33:44:55:66:77",
            "device_batteryLevel" : "42",
            "device_minorType" : "Keyboard"
          }
        },
        {
          "Side Earpiece" : {
            "device_address" : "34:0E:22:67:2F:10",
            "device_minorType" : "Headphones"
          }
        }
      ]
    }
  ]
}`

// Audio registry fixtures mirror `ioreg -r -d 2 -w 0 -c IOAudioEngine`: every
// engine root is followed by its IOAudioStream children, whose
// IOAudioStreamDirection (1 = input, 0 = output) is what separates microphone
// capture from playback.
const fixtureMediaAudioActive = `+-o AppleHDAEngineInput  <class AppleHDAEngine, id 0x1000001, registered, matched, active, busy 0, retain 6>
  | {
  |   "IOAudioEngineState" = 2
  |   "IOAudioEngineName" = "AppleHDAEngineInput"
  |   "IOAudioEngineNumActiveUserClients" = 1
  |   "IOUserClientCreator" = "pid 1234, Zoom"
  | }
  |
  +-o IOAudioStream  <class IOAudioStream, id 0x1000002, registered, matched, active, busy 0, retain 6>
    | {
    |   "IOAudioStreamDirection" = 1
    |   "IOAudioStreamFormat" = {"IOAudioStreamFormatBytesPerPacket"=4,"IOAudioStreamFormatChannels"=2}
    | }
`

const fixtureMediaAudioIdle = `+-o AppleHDAEngineInput  <class AppleHDAEngine, id 0x1000003, registered, matched, active, busy 0, retain 6>
  | {
  |   "IOAudioEngineState" = 0
  |   "IOAudioEngineName" = "AppleHDAEngineInput"
  |   "IOAudioEngineNumActiveUserClients" = 0
  | }
  |
  +-o IOAudioStream  <class IOAudioStream, id 0x1000004, registered, matched, active, busy 0, retain 6>
    | {
    |   "IOAudioStreamDirection" = 1
    | }
`

// Playback only: a running output engine must never read as microphone use.
const fixtureMediaAudioOutputActive = `+-o AppleHDAEngineOutput  <class AppleHDAEngine, id 0x1000005, registered, matched, active, busy 0, retain 6>
  | {
  |   "IOAudioEngineState" = 2
  |   "IOAudioEngineName" = "AppleHDAEngineOutput"
  |   "IOAudioEngineNumActiveUserClients" = 1
  |   "IOUserClientCreator" = "pid 4321, Music"
  | }
  |
  +-o IOAudioStream  <class IOAudioStream, id 0x1000006, registered, matched, active, busy 0, retain 6>
    | {
    |   "IOAudioStreamDirection" = 0
    | }
`

// A duplex headset engine: one running state covers both directions, so the
// microphone cannot be told apart from playback.
const fixtureMediaAudioDuplex = `+-o AppleUSBAudioEngine  <class AppleUSBAudioEngine, id 0x1000007, registered, matched, active, busy 0, retain 6>
  | {
  |   "IOAudioEngineState" = 2
  |   "IOAudioEngineNumActiveUserClients" = 1
  |   "IOUserClientCreator" = "pid 4321, Music"
  | }
  |
  +-o IOAudioStream  <class IOAudioStream, id 0x1000008, registered, matched, active, busy 0, retain 6>
    | {
    |   "IOAudioStreamDirection" = 0
    | }
  +-o IOAudioStream  <class IOAudioStream, id 0x1000009, registered, matched, active, busy 0, retain 6>
    | {
    |   "IOAudioStreamDirection" = 1
    | }
`

// An engine with no stream children (or a registry read without them): even a
// microphone-sounding name is not evidence of input capability.
const fixtureMediaAudioNoDirection = `+-o IOAudioEngine  <class IOAudioEngine, id 0x1, registered, matched, active, busy 0, retain 5>
    {
      "IOAudioEngineState" = 1
      "IOAudioEngineName" = "Built-in Microphone"
      "IOUserClientCreator" = "pid 1234, Zoom"
    }
`

// An input engine that exposes no activity evidence at all.
const fixtureMediaAudioInputUnmeasured = `+-o AppleHDAEngineInput  <class AppleHDAEngine, id 0x100000a, registered, matched, active, busy 0, retain 6>
  | {
  |   "IOAudioEngineName" = "AppleHDAEngineInput"
  | }
  |
  +-o IOAudioStream  <class IOAudioStream, id 0x100000b, registered, matched, active, busy 0, retain 6>
    | {
    |   "IOAudioStreamDirection" = 1
    | }
`

// Playback and capture at once: only the input engine's client is a mic
// client.
const fixtureMediaAudioInputAndOutputActive = fixtureMediaAudioOutputActive + fixtureMediaAudioActive

// An active engine with two stream children where the second exposes no
// direction: the unseen stream could be the microphone, so the engine is not
// input-only.
const fixtureMediaAudioPartialStreamDirection = `+-o AppleHDAEngineInput  <class AppleHDAEngine, id 0x100000c, registered, matched, active, busy 0, retain 6>
  | {
  |   "IOAudioEngineState" = 2
  |   "IOAudioEngineName" = "AppleHDAEngineInput"
  |   "IOAudioEngineNumActiveUserClients" = 1
  |   "IOUserClientCreator" = "pid 1234, Zoom"
  | }
  |
  +-o IOAudioStream  <class IOAudioStream, id 0x100000d, registered, matched, active, busy 0, retain 6>
    | {
    |   "IOAudioStreamDirection" = 1
    | }
  +-o IOAudioStream  <class IOAudioStream, id 0x100000e, registered, matched, active, busy 0, retain 6>
    | {
    |   "IOAudioStreamFormat" = {"IOAudioStreamFormatBytesPerPacket"=4,"IOAudioStreamFormatChannels"=2}
    | }
`

// A stream child whose direction contradicts itself.
const fixtureMediaAudioConflictingStreamDirection = `+-o AppleHDAEngineInput  <class AppleHDAEngine, id 0x100000f, registered, matched, active, busy 0, retain 6>
  | {
  |   "IOAudioEngineState" = 2
  |   "IOUserClientCreator" = "pid 1234, Zoom"
  | }
  |
  +-o IOAudioStream  <class IOAudioStream, id 0x1000010, registered, matched, active, busy 0, retain 6>
    | {
    |   "IOAudioStreamDirection" = 1
    |   "IOAudioStreamDirection" = 0
    | }
`

// A child node whose class cannot be read may hide a stream.
const fixtureMediaAudioUnknownChildClass = `+-o AppleHDAEngineInput  <class AppleHDAEngine, id 0x1000011, registered, matched, active, busy 0, retain 6>
  | {
  |   "IOAudioEngineState" = 2
  | }
  |
  +-o truncated-child-node
    | {
    |   "IOAudioStreamDirection" = 1
    | }
`

// Direction keys inlined in the engine's own dictionary instead of child
// nodes.
const fixtureMediaAudioInlineDirection = `+-o AppleHDAEngineInput  <class AppleHDAEngine, id 0x1000012, registered, matched, active, busy 0, retain 6>
  | {
  |   "IOAudioEngineState" = 2
  |   "IOAudioStreamDirection" = 1
  |   "IOUserClientCreator" = "pid 1234, Zoom"
  | }
`

// Mixed engines: an idle input engine plus a second engine whose only stream
// reports a direction outside {0, 1}. The unknown value must not round to
// output and turn the idle input engine into a confident "microphone idle".
const fixtureMediaAudioInvalidStreamDirection = fixtureMediaAudioIdle + `+-o AppleHDAEngineUnknown  <class AppleHDAEngine, id 0x1000013, registered, matched, active, busy 0, retain 6>
  | {
  |   "IOAudioEngineState" = 0
  | }
  |
  +-o IOAudioStream  <class IOAudioStream, id 0x1000014, registered, matched, active, busy 0, retain 6>
    | {
    |   "IOAudioStreamDirection" = 2
    | }
`

// The same mixed engines with a negative direction value.
const fixtureMediaAudioNegativeStreamDirection = fixtureMediaAudioIdle + `+-o AppleHDAEngineUnknown  <class AppleHDAEngine, id 0x1000015, registered, matched, active, busy 0, retain 6>
  | {
  |   "IOAudioEngineState" = 0
  | }
  |
  +-o IOAudioStream  <class IOAudioStream, id 0x1000016, registered, matched, active, busy 0, retain 6>
    | {
    |   "IOAudioStreamDirection" = -1
    | }
`

const fixtureMediaCameraActive = `+-o AppleCameraInterface  <class AppleCameraInterface, id 0x3, registered, matched>
    {
      "CameraInUse" = Yes
      "IOUserClientCreator" = "pid 5678, FaceTime"
    }
`

const fixtureMediaCameraIdle = `+-o AppleCameraInterface  <class AppleCameraInterface, id 0x4, registered, matched>
    {
      "CameraInUse" = No
    }
`

const fixtureSysctlBootTime = `{ sec = 1798218326, usec = 825225 } Sat Dec 26 01:05:26 2026`

const fixtureSysctlLoadAvg = `{ 5.74 5.13 4.96 }`
