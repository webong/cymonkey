import CoreMedia
import ReplayKit

/// Sends one broadcast to the target in the staged ticket. The ticket's grants
/// apply on top of whatever the system picker allows.
final class SampleHandler: RPBroadcastSampleHandler {
    private var ticket: TargetTicket?
    private var transport: DeviceTargetTransport?
    private var paused = false

    override func broadcastStarted(withSetupInfo setupInfo: [String: NSObject]?) {
        do {
            let approved = try TargetTicket.consume()
            let target = try DeviceTargetTransport(url: approved.endpoint, token: approved.token,
                video: true, audio: approved.audio, microphone: approved.microphone) { [weak self] error in
                    guard let self, let error else { return }
                    self.finishBroadcastWithError(error)
                }
            ticket = approved; transport = target
            target.connect()
        } catch { finishBroadcastWithError(error) }
    }

    override func processSampleBuffer(_ sample: CMSampleBuffer, with kind: RPSampleBufferType) {
        guard !paused, permits(kind), CMSampleBufferDataIsReady(sample) else { return }
        transport?.receive(sample, kind: kind)
    }

    override func broadcastPaused() { paused = true }
    override func broadcastResumed() { paused = false }
    override func broadcastFinished() { transport?.close(); transport = nil }

    private func permits(_ kind: RPSampleBufferType) -> Bool {
        kind == .video || (kind == .audioApp && ticket?.audio == true) || (kind == .audioMic && ticket?.microphone == true)
    }
}
