import AppKit

final class Launcher: NSObject, NSApplicationDelegate {
    private var processes: [Process] = []
    private var openedFiles = false

    func applicationDidFinishLaunching(_ notification: Notification) {
        DispatchQueue.main.asyncAfter(deadline: .now() + .milliseconds(350)) { [weak self] in
            guard let self = self, !self.openedFiles else { return }
            self.launch([])
        }
    }

    func application(_ sender: NSApplication, openFiles filenames: [String]) {
        openedFiles = true
        launch(filenames)
        sender.reply(toOpenOrPrint: .success)
    }

    private func launch(_ files: [String]) {
        guard let executable = Bundle.main.url(forAuxiliaryExecutable: "airprint-client") else {
            NSApp.terminate(nil)
            return
        }
        let process = Process()
        process.executableURL = executable
        process.arguments = files
        process.terminationHandler = { [weak self] finished in
            DispatchQueue.main.async {
                guard let self = self else { return }
                self.processes.removeAll { $0 === finished }
                if self.processes.isEmpty { NSApp.terminate(nil) }
            }
        }
        do {
            try process.run()
            processes.append(process)
        } catch {
            let alert = NSAlert(error: error)
            alert.runModal()
            if processes.isEmpty { NSApp.terminate(nil) }
        }
    }
}

let app = NSApplication.shared
let launcher = Launcher()
app.setActivationPolicy(.accessory)
app.delegate = launcher
app.run()
