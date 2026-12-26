// Writes a video's frames to stdout for main.go: a header (width and height as
// little-endian UInt32), then for each frame its time in microseconds (Int64)
// and one byte of brightness per pixel.
//
//   swiftc -O frames.swift -o frames && ./frames clip.mov 410
import AVFoundation

func fail(_ text: String) -> Never {
    FileHandle.standardError.write(Data((text + "\n").utf8))
    exit(1)
}

func bytes<T: FixedWidthInteger>(_ value: T) -> Data { withUnsafeBytes(of: value.littleEndian) { Data($0) } }

guard CommandLine.arguments.count == 3, let width = Int(CommandLine.arguments[2]), width > 0 else { fail("usage: frames <video> <width>") }
let asset = AVURLAsset(url: URL(fileURLWithPath: CommandLine.arguments[1]))
let loaded = DispatchSemaphore(value: 0)
var video: AVAssetTrack?
var size = CGSize.zero
Task {
    video = try? await asset.loadTracks(withMediaType: .video).first
    size = (try? await video?.load(.naturalSize)) ?? .zero
    loaded.signal()
}
loaded.wait()
guard let video, size.width > 0 else { fail("no video track in \(CommandLine.arguments[1])") }
let height = Int((size.height * CGFloat(width) / size.width).rounded())
let output = AVAssetReaderTrackOutput(track: video, outputSettings: [
    kCVPixelBufferPixelFormatTypeKey as String: kCVPixelFormatType_420YpCbCr8BiPlanarFullRange,
    kCVPixelBufferWidthKey as String: width, kCVPixelBufferHeightKey as String: height,
])
output.alwaysCopiesSampleData = false
guard let reader = try? AVAssetReader(asset: asset) else { fail("the video cannot be read") }
reader.add(output)
guard reader.startReading() else { fail("the video cannot be read: \(String(describing: reader.error))") }
let out = FileHandle.standardOutput
out.write(bytes(UInt32(width)) + bytes(UInt32(height)))
while let sample = output.copyNextSampleBuffer() {
    guard let image = CMSampleBufferGetImageBuffer(sample) else { continue }
    var frame = bytes(Int64(CMTimeGetSeconds(CMSampleBufferGetPresentationTimeStamp(sample)) * 1_000_000))
    CVPixelBufferLockBaseAddress(image, .readOnly)
    let row = CVPixelBufferGetBytesPerRowOfPlane(image, 0)
    let base = CVPixelBufferGetBaseAddressOfPlane(image, 0)!
    for y in 0..<height { frame.append(base.advanced(by: y * row).assumingMemoryBound(to: UInt8.self), count: width) }
    CVPixelBufferUnlockBaseAddress(image, .readOnly)
    out.write(frame)
}
if reader.status != .completed { fail("the video ended early: \(String(describing: reader.error))") }
