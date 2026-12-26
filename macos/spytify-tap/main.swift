// spytify-tap records the audio output of one application with a Core Audio
// process tap (macOS 14.2 and later) and writes it to stdout: one header line
//   SPYTIFY-TAP f32le <rate> <channels>
// then interleaved 32-bit float frames. It is spytifyd's macOS counterpart of
// pw-record. The processes to tap are matched by bundle id (or a bundle id
// prefix), executable name, or parent process, so a player that plays from a
// helper process is found too. It records at the rate of the device the
// player plays to, so nothing is resampled. When the set of matching
// processes, their device or the tap format changes, it exits with status 3
// and spytifyd starts it again.
//
// Usage: spytify-tap [--bundle-id ID]... [--name NAME]... [--pid PID]...
//                    [--mute] [--keep-awake] [--cable UID [--back UID|-]]
//                    [--list] [--plan]
//        spytify-tap --get-route | --set-route UID|-
//
// --keep-awake keeps the computer from going to sleep by itself while it
// runs (recorder.keep_awake).
//
// --cable says that VB-Cable, the device UID, is the system's default output
// for the session (player.protect_output): macOS cannot send one app to an
// output, so the player and every app that follows the default output play
// to the cable, and the player is recorded at the cable's rate whatever the
// user's output does. What reaches the cable is played on --back, the output
// the user had, or on another one while that one is gone. Without --back the
// user had chosen the cable, and nobody hears it. When spytifyd is gone, the
// helper makes --back the default output again, unless the user chose
// another one meanwhile; "-" for any output but the cable.
//
// --get-route taps nothing: it prints the cable and the default output, a
// device's UID or "-" for none:
//   cable <uid>
//   plays <uid>
// --set-route makes UID the default output, "-" for any output but the
// cable, the built-in one first.
//
// --list prints every process Core Audio knows. --plan taps nothing: it
// prints what a recording of the target would use, one tab-separated line
// each, a device being "<uid> <nominal rate> <name>" or "-" for none:
//   process <pid> <outputting> <name>   each matching process
//   playing <device>                    the device they play to
//   default <device>                    the default output device
//   clock <device>                      the device the recording runs at
//   cable <device>                      VB-Cable

import AudioToolbox
import CoreAudio
import Darwin
import Foundation

let exitChanged: Int32 = 3
let exitNoPermission: Int32 = 4

struct Options {
    var bundleIDs: [String] = []
    var names: [String] = []
    var pids: [pid_t] = []
    var mute = false
    var keepAwake = false
    var list = false
    var plan = false
    var cable: String?
    var back: String?
    var getRoute = false
    var setRoute: String?
}

func parseOptions() -> Options {
    var o = Options()
    var args = CommandLine.arguments.dropFirst().makeIterator()
    while let a = args.next() {
        switch a {
        case "--bundle-id": if let v = args.next() { o.bundleIDs.append(v) }
        case "--name": if let v = args.next() { o.names.append(v) }
        case "--pid": if let v = args.next(), let p = pid_t(v) { o.pids.append(p) }
        case "--mute": o.mute = true
        case "--keep-awake": o.keepAwake = true
        case "--list": o.list = true
        case "--plan": o.plan = true
        case "--cable": if let v = args.next() { o.cable = v }
        case "--back": if let v = args.next() { o.back = v }
        case "--get-route": o.getRoute = true
        case "--set-route": if let v = args.next() { o.setRoute = v }
        default:
            fputs("spytify-tap: unknown argument \(a)\n", stderr)
            exit(2)
        }
    }
    return o
}

func log(_ s: String) { fputs("spytify-tap: \(s)\n", stderr) }

// MARK: - Core Audio property helpers

func address(_ selector: AudioObjectPropertySelector, _ scope: AudioObjectPropertyScope = kAudioObjectPropertyScopeGlobal) -> AudioObjectPropertyAddress {
    AudioObjectPropertyAddress(mSelector: selector, mScope: scope, mElement: kAudioObjectPropertyElementMain)
}

func objectList(_ object: AudioObjectID, _ selector: AudioObjectPropertySelector, _ scope: AudioObjectPropertyScope = kAudioObjectPropertyScopeGlobal) -> [AudioObjectID] {
    var addr = address(selector, scope)
    var size: UInt32 = 0
    guard AudioObjectGetPropertyDataSize(object, &addr, 0, nil, &size) == noErr, size > 0 else { return [] }
    var ids = [AudioObjectID](repeating: 0, count: Int(size) / MemoryLayout<AudioObjectID>.size)
    guard AudioObjectGetPropertyData(object, &addr, 0, nil, &size, &ids) == noErr else { return [] }
    return ids
}

func scalar<T>(_ object: AudioObjectID, _ selector: AudioObjectPropertySelector, _ initial: T) -> T? {
    var addr = address(selector)
    var value = initial
    var size = UInt32(MemoryLayout<T>.size)
    let status = withUnsafeMutableBytes(of: &value) { AudioObjectGetPropertyData(object, &addr, 0, nil, &size, $0.baseAddress!) }
    return status == noErr ? value : nil
}

func string(_ object: AudioObjectID, _ selector: AudioObjectPropertySelector) -> String? {
    var addr = address(selector)
    var value: Unmanaged<CFString>?
    var size = UInt32(MemoryLayout<Unmanaged<CFString>?>.size)
    guard AudioObjectGetPropertyData(object, &addr, 0, nil, &size, &value) == noErr, let v = value else { return nil }
    return v.takeRetainedValue() as String
}

// MARK: - Process matching

struct AudioProcess {
    let object: AudioObjectID
    let pid: pid_t
    let bundleID: String
    let name: String
    let outputting: Bool
}

func processName(_ pid: pid_t) -> String {
    var buf = [CChar](repeating: 0, count: Int(MAXPATHLEN))
    if proc_pidpath(pid, &buf, UInt32(buf.count)) > 0 {
        return URL(fileURLWithPath: String(cString: buf)).lastPathComponent
    }
    return ""
}

func parent(_ pid: pid_t) -> pid_t {
    var info = kinfo_proc()
    var size = MemoryLayout<kinfo_proc>.size
    var mib: [Int32] = [CTL_KERN, KERN_PROC, KERN_PROC_PID, pid]
    guard sysctl(&mib, 4, &info, &size, nil, 0) == 0, size > 0 else { return 0 }
    return info.kp_eproc.e_ppid
}

func audioProcesses() -> [AudioProcess] {
    objectList(AudioObjectID(kAudioObjectSystemObject), kAudioHardwarePropertyProcessObjectList).compactMap { obj in
        guard let pid: pid_t = scalar(obj, kAudioProcessPropertyPID, pid_t(0)) else { return nil }
        let running: UInt32 = scalar(obj, kAudioProcessPropertyIsRunningOutput, UInt32(0)) ?? 0
        return AudioProcess(object: obj, pid: pid, bundleID: string(obj, kAudioProcessPropertyBundleID) ?? "",
                            name: processName(pid), outputting: running != 0)
    }
}

func normalized(_ s: String) -> String {
    var n = s.lowercased()
    for suffix in [".app", ".exe"] where n.hasSuffix(suffix) { n.removeLast(suffix.count) }
    return n
}

let ownPID = getpid()

func matches(_ p: AudioProcess, _ o: Options) -> Bool {
    // The recorder is an audio client too; never tap it.
    if p.pid == ownPID || ["spytify-tap", "spytifyd"].contains(p.name) { return false }
    for id in o.bundleIDs where !id.isEmpty {
        if p.bundleID == id || p.bundleID.hasPrefix(id + ".") { return true }
    }
    let names = o.names.map(normalized)
    var pid = p.pid
    for _ in 0..<16 where pid > 1 {
        if o.pids.contains(pid) || names.contains(normalized(processName(pid))) { return true }
        pid = parent(pid)
    }
    return false
}

func targets(_ o: Options) -> [AudioProcess] { audioProcesses().filter { matches($0, o) } }

// MARK: - Tap

// The aggregate device runs at the rate of its main device, and Core Audio
// resamples the tap to it. So the main device is the one the player plays to,
// whose rate the tap already has: nothing is resampled. Another device, such
// as the one for alert sounds (a Bluetooth headset in call mode runs at
// 16 kHz), would resample the music.
func playerOutputDevice(_ processes: [AudioObjectID]) -> AudioObjectID? {
    for p in processes {
        if let dev = objectList(p, kAudioProcessPropertyDevices, kAudioObjectPropertyScopeOutput).first { return dev }
    }
    return nil
}

// Before the player outputs, the device it will most likely play to.
func defaultOutputDevice() -> AudioObjectID? {
    scalar(AudioObjectID(kAudioObjectSystemObject), kAudioHardwarePropertyDefaultOutputDevice, AudioObjectID(0))
}

// The aggregate's main device. A recording and --plan both choose here.
func clockDevice(_ processes: [AudioObjectID]) -> AudioObjectID? {
    playerOutputDevice(processes) ?? defaultOutputDevice()
}

// Whether the tap must start again on another device. A paused player plays
// to no device; then only a new default output counts.
func moved(playing: AudioObjectID?, clock: AudioObjectID?, defaultNow: AudioObjectID?, defaultAtStart: AudioObjectID?) -> Bool {
    if let playing { return playing != clock }
    return defaultNow != defaultAtStart
}

// A --plan device: uid, nominal rate and name, or "-".
func describe(_ dev: AudioObjectID?) -> String {
    guard let dev, let uid = string(dev, kAudioDevicePropertyDeviceUID) else { return "-" }
    let rate: Float64 = scalar(dev, kAudioDevicePropertyNominalSampleRate, Float64(0)) ?? 0
    return "\(uid)\t\(Int(rate))\t\(string(dev, kAudioObjectPropertyName) ?? "")"
}

// A device's transport type as Core Audio gives it, such as
// kAudioDeviceTransportTypeBluetooth; 0 when the device gives none. It is
// the one reader of it: transport says it in the tap line, and
// fallbackOutput chooses an output by it.
func transportCode(_ dev: AudioObjectID) -> UInt32 {
    scalar(dev, kAudioDevicePropertyTransportType, UInt32(0)) ?? 0
}

// A device's transport type, Core Audio's four-character code without its
// trailing spaces, such as "usb" or "blue" for Bluetooth, which the tap line
// ends with and the recorder reads; nil when the device gives none, or a code
// of other characters than letters and digits. It never names the device.
func transport(_ dev: AudioObjectID) -> String? {
    let code = transportCode(dev)
    guard code != 0 else { return nil }
    let bytes = ([24, 16, 8, 0] as [UInt32]).map { UInt8(truncatingIfNeeded: code >> $0) }
    let s = String(decoding: bytes, as: UTF8.self).trimmingCharacters(in: .whitespaces)
    guard !s.isEmpty, s.allSatisfy({ $0.isASCII && ($0.isLetter || $0.isNumber) }) else { return nil }
    return s
}

func failure(_ status: OSStatus, _ text: String) -> NSError {
    NSError(domain: "spytify-tap", code: Int(status), userInfo: [NSLocalizedDescriptionKey: text])
}

// MARK: - Output

// stdoutGone is set once spytifyd no longer reads what the helper writes: it
// is gone, and the helper ends. FileHandle.write would raise instead, and
// end the helper before it could give the user's output back.
var stdoutGone = false

func emit(_ bytes: UnsafeRawBufferPointer) {
    guard var p = bytes.baseAddress else { return }
    var left = bytes.count
    while left > 0 && !stdoutGone {
        let n = Darwin.write(STDOUT_FILENO, p, left)
        if n > 0 {
            p += n
            left -= n
        } else if n < 0 && errno == EINTR {
            continue
        } else {
            stdoutGone = true
        }
    }
}

// MARK: - Virtual output (player.protect_output)

func allDevices() -> [AudioObjectID] {
    objectList(AudioObjectID(kAudioObjectSystemObject), kAudioHardwarePropertyDevices)
}

func deviceUID(_ dev: AudioObjectID) -> String? { string(dev, kAudioDevicePropertyDeviceUID) }

func findDevice(_ uid: String) -> AudioObjectID? { allDevices().first { deviceUID($0) == uid } }

func hasOutput(_ dev: AudioObjectID) -> Bool {
    !objectList(dev, kAudioDevicePropertyStreams, kAudioObjectPropertyScopeOutput).isEmpty
}

func nominalRate(_ dev: AudioObjectID) -> Float64 { scalar(dev, kAudioDevicePropertyNominalSampleRate, Float64(0)) ?? 0 }

// VB-Cable, VB-Audio's virtual cable: one device that gives on its input
// what reaches its output.
func findCable() -> AudioObjectID? {
    allDevices().first { dev in
        let name = (string(dev, kAudioObjectPropertyName) ?? "").lowercased()
        let maker = (string(dev, kAudioObjectPropertyManufacturer) ?? "").lowercased()
        return hasOutput(dev) && (name.hasPrefix("vb-cable") || (maker.contains("vb-audio") && name.contains("cable")))
    }
}

// An output for the user that is not the cable, when theirs is gone: the
// built-in one first. Aggregate and virtual devices are nobody's speakers.
func fallbackOutput(not cable: AudioObjectID?) -> AudioObjectID? {
    let skip = [UInt32(kAudioDeviceTransportTypeAggregate), UInt32(kAudioDeviceTransportTypeVirtual)]
    let outputs = allDevices().filter { $0 != cable && hasOutput($0) && !skip.contains(transportCode($0)) }
    return outputs.first { transportCode($0) == UInt32(kAudioDeviceTransportTypeBuiltIn) } ?? outputs.first
}

func setDefaultOutput(_ dev: AudioObjectID) -> OSStatus {
    var addr = address(kAudioHardwarePropertyDefaultOutputDevice)
    var id = dev
    return AudioObjectSetPropertyData(AudioObjectID(kAudioObjectSystemObject), &addr, 0, nil, UInt32(MemoryLayout<AudioObjectID>.size), &id)
}

// setRoute makes the output uid the default one, "-" for any output but the
// cable, and waits up to a second for the system to say so.
func setRoute(_ uid: String) -> Bool {
    let cable = findCable()
    let dev = uid == "-" ? fallbackOutput(not: cable) : findDevice(uid).flatMap { hasOutput($0) ? $0 : nil }
    guard let dev else {
        log(uid == "-" ? "no output but the virtual cable" : "no such output")
        return false
    }
    let status = setDefaultOutput(dev)
    guard status == noErr else {
        log("the default output could not be set (\(status))")
        return false
    }
    var tries = 0
    while defaultOutputDevice() != dev && tries < 20 {
        pause(0.05)
        tries += 1
    }
    guard defaultOutputDevice() == dev else {
        log("the default output did not change")
        return false
    }
    return true
}

// giveBack makes the output the user had the default one again, unless they
// chose another one meanwhile.
func giveBack(_ back: String, cable: String) {
    guard let c = findDevice(cable), defaultOutputDevice() == c else { return }
    if !setRoute(back) && back != "-" { _ = setRoute("-") }
}

// Loopback plays what reaches the cable on the user's output, so that the
// player and the other apps are still heard: a tap of every process on the
// cable but this one, in a private aggregate device run by that output, which
// Core Audio resamples the tap to and keeps in step with (drift
// compensation). Nothing changes the cable's rate, which the recording runs
// at. The tap's channels are read as Recorder reads its own.
final class Loopback {
    let device: AudioObjectID
    let rate: Float64
    let tapID: AudioObjectID
    let aggregateID: AudioObjectID
    var procID: AudioDeviceIOProcID?
    let since = Date()
    // calls counts the aggregate's IO cycles: none means nothing is heard.
    var calls = 0

    init(cable: String, device: AudioObjectID) throws {
        guard let out = deviceUID(device) else { throw failure(1, "the output has no UID") }
        self.device = device
        rate = nominalRate(device)
        let me = audioProcesses().filter { $0.pid == ownPID }.map(\.object)
        let desc = CATapDescription(excludingProcesses: me, deviceUID: cable, stream: 0)
        desc.uuid = UUID()
        desc.name = "spytify-hear"
        desc.isPrivate = true
        var tap = AudioObjectID(0)
        var status = AudioHardwareCreateProcessTap(desc, &tap)
        guard status == noErr else { throw failure(status, "AudioHardwareCreateProcessTap failed (\(status))") }
        tapID = tap
        let description: [String: Any] = [
            kAudioAggregateDeviceNameKey: "spytify-hear",
            kAudioAggregateDeviceUIDKey: "org.spytify.hear." + UUID().uuidString,
            kAudioAggregateDeviceIsPrivateKey: true,
            kAudioAggregateDeviceIsStackedKey: false,
            kAudioAggregateDeviceTapAutoStartKey: true,
            kAudioAggregateDeviceMainSubDeviceKey: out,
            kAudioAggregateDeviceSubDeviceListKey: [[kAudioSubDeviceUIDKey: out]],
            kAudioAggregateDeviceTapListKey: [[kAudioSubTapDriftCompensationKey: true, kAudioSubTapUIDKey: desc.uuid.uuidString]],
        ]
        var agg = AudioObjectID(0)
        status = AudioHardwareCreateAggregateDevice(description as CFDictionary, &agg)
        guard status == noErr else {
            AudioHardwareDestroyProcessTap(tap)
            throw failure(status, "AudioHardwareCreateAggregateDevice failed (\(status))")
        }
        aggregateID = agg
    }

    // start runs the IO block on the device's own thread, as an output needs.
    func start() throws {
        let status = AudioDeviceCreateIOProcIDWithBlock(&procID, aggregateID, nil) { [self] _, input, _, output, _ in
            calls &+= 1
            play(UnsafeMutableAudioBufferListPointer(UnsafeMutablePointer(mutating: input)), into: UnsafeMutableAudioBufferListPointer(output))
        }
        guard status == noErr, let proc = procID else { throw failure(status, "AudioDeviceCreateIOProcIDWithBlock failed (\(status))") }
        let running = AudioDeviceStart(aggregateID, proc)
        guard running == noErr else { throw failure(running, "AudioDeviceStart failed (\(running))") }
    }

    func stop() {
        if let proc = procID {
            AudioDeviceStop(aggregateID, proc)
            AudioDeviceDestroyIOProcID(aggregateID, proc)
        }
        AudioHardwareDestroyAggregateDevice(aggregateID)
        AudioHardwareDestroyProcessTap(tapID)
    }
}

// sample is a channel's sample in a buffer list, counting the channels of
// every buffer in turn; 0 past its end.
func sample(_ list: UnsafeMutableAudioBufferListPointer, _ channel: Int, _ frame: Int) -> Float {
    var c = channel
    for b in list {
        let n = Int(b.mNumberChannels)
        if c < n {
            guard let data = b.mData?.assumingMemoryBound(to: Float.self), frame < Int(b.mDataByteSize) / (MemoryLayout<Float>.size * n) else { return 0 }
            return data[frame * n + c]
        }
        c -= n
    }
    return 0
}

// play copies the tap's channels to the output's, both mixed for an output
// of one channel, and silence to the channels the tap has not.
func play(_ input: UnsafeMutableAudioBufferListPointer, into output: UnsafeMutableAudioBufferListPointer) {
    let inChannels = input.reduce(0) { $0 + Int($1.mNumberChannels) }
    let outChannels = output.reduce(0) { $0 + Int($1.mNumberChannels) }
    var first = 0
    for b in output {
        let n = Int(b.mNumberChannels)
        defer { first += n }
        guard n > 0, let data = b.mData?.assumingMemoryBound(to: Float.self) else { continue }
        let frames = Int(b.mDataByteSize) / (MemoryLayout<Float>.size * n)
        for f in 0..<frames {
            for k in 0..<n {
                let c = first + k
                var v: Float = 0
                if outChannels == 1 && inChannels >= 2 {
                    v = (sample(input, 0, f) + sample(input, 1, f)) / 2
                } else if c < inChannels {
                    v = sample(input, c, f)
                }
                data[f * n + k] = v
            }
        }
    }
}

final class Recorder {
    let tapID: AudioObjectID
    let aggregateID: AudioObjectID
    var procID: AudioDeviceIOProcID?
    let format: AudioStreamBasicDescription
    let queue = DispatchQueue(label: "spytify-tap.io", qos: .userInitiated)
    var interleaved = [Float]()

    init(processes: [AudioObjectID], device: AudioObjectID?, mute: Bool) throws {
        let desc = CATapDescription(stereoMixdownOfProcesses: processes)
        desc.uuid = UUID()
        desc.name = "spytify-tap"
        desc.isPrivate = true
        desc.muteBehavior = mute ? .muted : .unmuted
        var tap = AudioObjectID(0)
        var status = AudioHardwareCreateProcessTap(desc, &tap)
        guard status == noErr else { throw NSError(domain: "spytify-tap", code: Int(status), userInfo: [NSLocalizedDescriptionKey: "AudioHardwareCreateProcessTap failed (\(status))"]) }
        tapID = tap

        guard let fmt: AudioStreamBasicDescription = scalar(tap, kAudioTapPropertyFormat, AudioStreamBasicDescription()) else {
            AudioHardwareDestroyProcessTap(tap)
            throw NSError(domain: "spytify-tap", code: 1, userInfo: [NSLocalizedDescriptionKey: "tap format unavailable"])
        }
        if fmt.mFormatID != kAudioFormatLinearPCM || fmt.mFormatFlags & kAudioFormatFlagIsFloat == 0 || fmt.mBitsPerChannel != 32 {
            AudioHardwareDestroyProcessTap(tap)
            throw NSError(domain: "spytify-tap", code: 1, userInfo: [NSLocalizedDescriptionKey: "unexpected tap format \(fmt)"])
        }
        format = fmt

        var description: [String: Any] = [
            kAudioAggregateDeviceNameKey: "spytify-tap",
            kAudioAggregateDeviceUIDKey: "org.spytify.tap." + UUID().uuidString,
            kAudioAggregateDeviceIsPrivateKey: true,
            kAudioAggregateDeviceIsStackedKey: false,
            kAudioAggregateDeviceTapAutoStartKey: true,
            kAudioAggregateDeviceTapListKey: [[kAudioSubTapDriftCompensationKey: true, kAudioSubTapUIDKey: desc.uuid.uuidString]],
        ]
        if let dev = device, let out = string(dev, kAudioDevicePropertyDeviceUID) {
            description[kAudioAggregateDeviceMainSubDeviceKey] = out
            description[kAudioAggregateDeviceSubDeviceListKey] = [[kAudioSubDeviceUIDKey: out]]
        }
        var agg = AudioObjectID(0)
        status = AudioHardwareCreateAggregateDevice(description as CFDictionary, &agg)
        guard status == noErr else {
            AudioHardwareDestroyProcessTap(tap)
            throw NSError(domain: "spytify-tap", code: Int(status), userInfo: [NSLocalizedDescriptionKey: "AudioHardwareCreateAggregateDevice failed (\(status))"])
        }
        aggregateID = agg
    }

    // Frames arrive at the aggregate device's rate, which follows its main
    // device, not at the rate the tap format reports.
    var rate: Float64 {
        scalar(aggregateID, kAudioDevicePropertyNominalSampleRate, Float64(0)) ?? format.mSampleRate
    }

    func start() throws {
        let channels = Int(format.mChannelsPerFrame)
        let nonInterleaved = format.mFormatFlags & kAudioFormatFlagIsNonInterleaved != 0
        let status = AudioDeviceCreateIOProcIDWithBlock(&procID, aggregateID, queue) { [self] _, input, _, _, _ in
            let buffers = UnsafeMutableAudioBufferListPointer(UnsafeMutablePointer(mutating: input))
            guard buffers.count > 0 else { return }
            if !nonInterleaved {
                // One buffer, already interleaved.
                let b = buffers[0]
                if let data = b.mData, b.mDataByteSize > 0 {
                    emit(UnsafeRawBufferPointer(start: data, count: Int(b.mDataByteSize)))
                }
                return
            }
            let frames = Int(buffers[0].mDataByteSize) / MemoryLayout<Float>.size
            if interleaved.count != frames * channels { interleaved = [Float](repeating: 0, count: frames * channels) }
            for (c, b) in buffers.prefix(channels).enumerated() {
                guard let p = b.mData?.assumingMemoryBound(to: Float.self) else { continue }
                for i in 0..<frames { interleaved[i * channels + c] = p[i] }
            }
            interleaved.withUnsafeBytes(emit)
        }
        guard status == noErr, let proc = procID else { throw NSError(domain: "spytify-tap", code: Int(status), userInfo: [NSLocalizedDescriptionKey: "AudioDeviceCreateIOProcIDWithBlock failed (\(status))"]) }
        let header = "SPYTIFY-TAP f32le \(Int(rate)) \(channels)\n"
        Array(header.utf8).withUnsafeBytes(emit)
        let started = AudioDeviceStart(aggregateID, proc)
        guard started == noErr else { throw NSError(domain: "spytify-tap", code: Int(started), userInfo: [NSLocalizedDescriptionKey: "AudioDeviceStart failed (\(started))"]) }
    }

    func stop() {
        if let proc = procID {
            AudioDeviceStop(aggregateID, proc)
            AudioDeviceDestroyIOProcID(aggregateID, proc)
        }
        AudioHardwareDestroyAggregateDevice(aggregateID)
        AudioHardwareDestroyProcessTap(tapID)
    }
}

// MARK: - Main

let options = parseOptions()
signal(SIGPIPE, SIG_IGN)

// A command-line tool has no run loop for the HAL's notifications; without
// this the process list it returns never changes.
do {
    var addr = address(kAudioHardwarePropertyRunLoop)
    var loop: UnsafeMutableRawPointer? = nil // a NULL CFRunLoopRef
    _ = AudioObjectSetPropertyData(AudioObjectID(kAudioObjectSystemObject), &addr, 0, nil, UInt32(MemoryLayout<UnsafeMutableRawPointer?>.size), &loop)
}

func pause(_ seconds: TimeInterval) {
    RunLoop.current.run(until: Date().addingTimeInterval(seconds))
}

if options.list {
    for p in audioProcesses() {
        print("pid=\(p.pid) name=\(p.name) bundle=\(p.bundleID) output=\(p.outputting)")
    }
    exit(0)
}
if options.getRoute {
    print("cable " + (findCable().flatMap(deviceUID) ?? "-"))
    print("plays " + (defaultOutputDevice().flatMap(deviceUID) ?? "-"))
    exit(0)
}
if let uid = options.setRoute {
    exit(setRoute(uid) ? 0 : 1)
}
if options.bundleIDs.isEmpty && options.names.isEmpty && options.pids.isEmpty {
    log("give at least one --bundle-id, --name or --pid")
    exit(2)
}
if options.plan {
    let found = targets(options)
    let objects = found.map(\.object)
    for p in found { print("process\t\(p.pid)\t\(p.outputting)\t\(p.name)") }
    print("playing\t" + describe(playerOutputDevice(objects)))
    print("default\t" + describe(defaultOutputDevice()))
    print("clock\t" + describe(clockDevice(objects)))
    print("cable\t" + describe(findCable()))
    exit(0)
}

// With --keep-awake, the computer must not go to sleep by itself while the
// helper runs, which is as long as the session's capture; the screen may turn
// off. macOS ends the activity with the process.
let awake: NSObjectProtocol? = options.keepAwake ? ProcessInfo.processInfo.beginActivity(options: .idleSystemSleepDisabled, reason: "Spytify is recording") : nil

var recorder: Recorder?
var loopback: Loopback?
func shutdown(_ code: Int32) -> Never {
    loopback?.stop()
    recorder?.stop()
    exit(code)
}
for s in [SIGINT, SIGTERM, SIGHUP] {
    signal(s) { _ in loopback?.stop(); recorder?.stop(); exit(0) }
}

// unheard is set once the cable could not be played on the user's output:
// the output is given back, and this run does not try again.
var unheard = false
var said = ""
func say(_ s: String) {
    if s != said { log(s); said = s }
}

// hearOn is the output the cable is played on: --back, or another one while
// it is gone.
func hearOn(_ cable: String) -> AudioObjectID? {
    let c = findDevice(cable)
    if let back = options.back, back != "-", let own = findDevice(back), own != c, hasOutput(own) { return own }
    return fallbackOutput(not: c)
}

// tend ends the helper once spytifyd is gone, giving the user's output back
// with --cable. With --cable, it also keeps what reaches the cable heard,
// on the output the user had or another while that one is gone. It runs
// between the helper's other checks.
func tend() {
    if stdoutGone || getppid() == 1 {
        if let cable = options.cable, let back = options.back { giveBack(back, cable: cable) }
        shutdown(0)
    }
    guard let cable = options.cable, !unheard else { return }
    guard let back = options.back else {
        say("the player is not played again: the virtual cable was the system's output before the session, where nobody hears it")
        return
    }
    let want = hearOn(cable)
    if let l = loopback, l.device != want || nominalRate(l.device) != l.rate {
        l.stop()
        loopback = nil
    }
    guard let want else {
        say("the player cannot be heard: no output but the virtual cable")
        return
    }
    if loopback == nil {
        do {
            let l = try Loopback(cable: cable, device: want)
            do { try l.start() } catch { l.stop(); throw error }
            loopback = l
            say(deviceUID(want) == back ? "the player is heard on the output it had" : "the player is heard on another output: the one it had is gone")
        } catch {
            log("the player cannot be heard: \(error.localizedDescription); the system's output is given back, and the session records as before")
            unheard = true
            giveBack(back, cable: cable)
            return
        }
    }
    if let l = loopback, l.calls == 0, Date().timeIntervalSince(l.since) > 3 {
        log("the player is not heard: no audio came from the virtual cable in 3 s; the system's output is given back, and the session records as before")
        l.stop()
        loopback = nil
        unheard = true
        giveBack(back, cable: cable)
    }
}
tend()

var waiting = false
var current: Set<AudioObjectID> = []
var device: AudioObjectID?
while recorder == nil {
    tend()
    let found = targets(options)
    if found.isEmpty {
        if !waiting { log("waiting for the target's audio"); waiting = true }
        pause(0.25)
        continue
    }
    let objects = found.map(\.object)
    current = Set(objects)
    device = clockDevice(objects)
    do {
        let r = try Recorder(processes: Array(current), device: device, mute: options.mute)
        try r.start()
        recorder = r
        let on = device.flatMap { string($0, kAudioObjectPropertyName) } ?? "no output device"
        let over = device.flatMap { transport($0) }.map { ", transport \($0)" } ?? ""
        log("tapping " + found.map { "\($0.name)[\($0.pid)]" }.joined(separator: ", ") + " on \(on) at \(Int(r.rate)) Hz (tap reports \(Int(r.format.mSampleRate)) Hz)\(over)")
    } catch {
        log("\(error.localizedDescription)")
        shutdown(1)
    }
}

// Follow the player: a new helper process, an exit, or a new output device
// means a new tap.
let startFormat = recorder!.format
let startRate = recorder!.rate
let startDefault = defaultOutputDevice()
while true {
    pause(0.5)
    tend()
    let found = targets(options).map(\.object)
    let now = Set(found)
    let fmt: AudioStreamBasicDescription? = scalar(recorder!.tapID, kAudioTapPropertyFormat, AudioStreamBasicDescription())
    let away = moved(playing: playerOutputDevice(found), clock: device, defaultNow: defaultOutputDevice(), defaultAtStart: startDefault)
    if now != current || recorder!.rate != startRate || fmt?.mSampleRate != startFormat.mSampleRate || fmt?.mChannelsPerFrame != startFormat.mChannelsPerFrame || away {
        log("target processes or output format changed")
        shutdown(exitChanged)
    }
}
