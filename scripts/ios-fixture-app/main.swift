import AuthenticationServices
import UIKit
import UserNotifications

// APEX lab fixture: each button shows its result after a known delay, so a
// measured step time can be compared with the truth.
final class Home: UIViewController, ASWebAuthenticationPresentationContextProviding {
    let stack = UIStackView()
    let more = UIStackView()
    let ends = UIStackView()
    var signIn: ASWebAuthenticationSession?
    let result = UILabel()
    let spinner = UIActivityIndicatorView(style: .large)
    let box = UIView()
    let stopped = UIActivityIndicatorView(style: .large)
    let turning = UIActivityIndicatorView(style: .large)
    let url = UITextField()

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .systemBackground
        for (column, x) in [(stack, 40), (more, 280), (ends, 690)] {
            column.axis = .vertical
            column.spacing = 12
            column.alignment = .leading
            view.addSubview(column)
            column.translatesAutoresizingMaskIntoConstraints = false
            column.leadingAnchor.constraint(equalTo: view.leadingAnchor, constant: CGFloat(x)).isActive = true
            column.topAnchor.constraint(equalTo: view.topAnchor, constant: 60).isActive = true
        }
        for ms in [0, 500, 1000, 3000] { add("delay\(ms)") { [weak self] in self?.show("ready\(ms)", after: ms) } }
        add("spin2000") { [weak self] in
            self?.spinner.startAnimating()
            self?.show("spun", after: 2000) { self?.spinner.stopAnimating() }
        }
        add("animate") { [weak self] in self?.animate() }
        add("calm") { [weak self] in self?.calm() }
        add("nothing") {}
        add("freeze8") { [weak self] in
            Thread.sleep(forTimeInterval: 8)
            self?.show("thawed", after: 0)
        }
        add("crash") { fatalError("fixture crash") }
        add("reset") { [weak self] in self?.set("idle", text: "idle") }
        set("idle", text: "idle")
        stack.addArrangedSubview(result)
        spinner.accessibilityIdentifier = "spinner"
        stack.addArrangedSubview(spinner)
        box.frame = CGRect(x: 600, y: 100, width: 60, height: 60)
        box.backgroundColor = .systemOrange
        view.addSubview(box)
        addMore()
        addEnds()
    }

    /// The third column: ways an app ends or stops answering, and screens of
    /// other processes in front of it.
    func addEnds() {
        add("abort", to: ends) { abort() }
        add("exit0", to: ends) { exit(0) }
        add("segv", to: ends) { UnsafeMutablePointer<Int>(bitPattern: 8)!.pointee = 1 }
        add("freeze3", to: ends) { [weak self] in
            Thread.sleep(forTimeInterval: 3)
            self?.show("thawed3", after: 0)
        }
        add("freezeforever", to: ends) { while true { Thread.sleep(forTimeInterval: 60) } }
        add("busy", to: ends) { [weak self] in self?.busy("busydone", pause: 0) }
        add("busy90", to: ends) { [weak self] in self?.busy("busy90done", pause: 10) }
        add("signin", to: ends) { [weak self] in self?.openSignIn() }
        add("dialog", to: ends) { UNUserNotificationCenter.current().requestAuthorization(options: [.alert]) { _, _ in } }
    }

    /// Opens the address in the url field in a web sign-in sheet. Such a sheet
    /// takes web addresses only.
    func openSignIn() {
        view.endEditing(true)
        var address = URL(string: "http://127.0.0.1:8080/")!
        if let typed = URL(string: url.text ?? ""), ["http", "https"].contains(typed.scheme?.lowercased()) { address = typed }
        let session = ASWebAuthenticationSession(url: address, callbackURLScheme: "apexfixture") { _, _ in }
        session.presentationContextProvider = self
        signIn = session
        session.start()
    }

    func presentationAnchor(for _: ASWebAuthenticationSession) -> ASPresentationAnchor { view.window! }

    /// Blocks the main thread for 100 ms at a time during 8 s, with a pause of
    /// so many milliseconds between two blocks.
    func busy(_ id: String, pause: Int) {
        let tapped = Date()
        func block() {
            Thread.sleep(forTimeInterval: 0.1)
            if Date().timeIntervalSince(tapped) >= 8 {
                set(id, text: id)
                log(id, since: tapped)
            } else if pause == 0 {
                DispatchQueue.main.async { block() }
            } else {
                DispatchQueue.main.asyncAfter(deadline: .now() + .milliseconds(pause)) { block() }
            }
        }
        block()
    }

    /// The second column: work on the main thread, a stopped indicator beside
    /// a turning one, a highlight that changes nothing, and a request.
    func addMore() {
        add("work", to: more) { [weak self] in self?.work() }
        add("twoindicators", to: more) { [weak self] in
            self?.turning.startAnimating()
            self?.show("oneleft", after: 3000) { self?.turning.stopAnimating() }
        }
        // Both stay on the screen when they are stopped.
        for (indicator, id) in [(stopped, "stopped"), (turning, "turning")] {
            indicator.hidesWhenStopped = false
            indicator.accessibilityIdentifier = id
            more.addArrangedSubview(indicator)
        }
        let highlight = add("highlight", to: more) {}
        highlight.addAction(UIAction { [weak highlight] _ in
            highlight?.isSelected = true
            DispatchQueue.main.asyncAfter(deadline: .now() + .milliseconds(400)) { highlight?.isSelected = false }
        }, for: .primaryActionTriggered)
        url.accessibilityIdentifier = "url"
        url.placeholder = "http://localhost:8080/"
        url.borderStyle = .roundedRect
        url.keyboardType = .URL
        url.autocapitalizationType = .none
        url.autocorrectionType = .no
        url.widthAnchor.constraint(equalToConstant: 260).isActive = true
        more.addArrangedSubview(url)
        add("fetch", to: more) { [weak self] in self?.fetch() }
        add("push", to: more) { [weak self] in self?.push() }
        let list = UILabel()
        list.text = "list"
        list.accessibilityIdentifier = "list"
        list.isAccessibilityElement = true
        more.addArrangedSubview(list)
    }

    @discardableResult
    func add(_ id: String, to column: UIStackView? = nil, _ run: @escaping () -> Void) -> UIButton {
        let button = UIButton(type: .system, primaryAction: UIAction(title: id) { _ in run() })
        button.accessibilityIdentifier = id
        (column ?? stack).addArrangedSubview(button)
        return button
    }

    /// The result label: its identifier says which result is shown.
    func set(_ id: String, text: String) {
        result.text = text
        result.accessibilityIdentifier = id
    }

    func log(_ id: String, since tapped: Date) {
        NSLog("APEXFIXTURE %@ shown at %.3f, %.0f ms after the tap", id, Date().timeIntervalSince1970, Date().timeIntervalSince(tapped) * 1000)
    }

    func show(_ id: String, after ms: Int, _ also: @escaping () -> Void = {}) {
        let tapped = Date()
        DispatchQueue.main.asyncAfter(deadline: .now() + .milliseconds(ms)) {
            also()
            self.set(id, text: id)
            self.log(id, since: tapped)
        }
    }

    /// A fixed amount of work in 200 slices on the main thread. The run loop
    /// turns between the slices, so a screen read is answered there and its
    /// cost shows in the time the work took.
    func work() {
        let tapped = Date()
        var value = 0.5
        func slice(_ left: Int) {
            for _ in 0..<400_000 { value = sin(value) + 1 }
            if left > 1 {
                DispatchQueue.main.async { slice(left - 1) }
                return
            }
            // The value is shown so that the compiler keeps the work.
            set("worked", text: String(format: "worked in %.0f ms (%.3f)", Date().timeIntervalSince(tapped) * 1000, value))
            log("worked", since: tapped)
        }
        slice(200)
    }

    /// Requests the address in the url field and shows the status.
    func fetch() {
        let tapped = Date()
        view.endEditing(true)
        guard let address = URL(string: url.text ?? ""), address.scheme != nil else {
            set("fetchfailed", text: "not an address")
            return
        }
        URLSession.shared.dataTask(with: URLRequest(url: address, cachePolicy: .reloadIgnoringLocalCacheData)) { _, response, error in
            DispatchQueue.main.async {
                let id = error == nil ? "fetched" : "fetchfailed"
                let status = (response as? HTTPURLResponse)?.statusCode ?? 0
                self.set(id, text: error?.localizedDescription ?? "status \(status)")
                self.log(id, since: tapped)
            }
        }.resume()
    }

    /// Slides a second screen in. While a slide runs, both screens are in the
    /// view hierarchy, as in any app with a navigation controller.
    func push() {
        let detail = Detail()
        detail.back = { [weak self] in self?.slide(to: "list") { $0.popViewController(animated: true) } }
        slide(to: "detail") { $0.pushViewController(detail, animated: true) }
    }

    /// The log line comes at the end of the slide.
    func slide(to id: String, _ move: (UINavigationController) -> Void) {
        let tapped = Date()
        guard let navigation = navigationController else { return }
        move(navigation)
        navigation.transitionCoordinator?.animate(alongsideTransition: nil) { _ in self.log(id, since: tapped) }
    }

    func animate() {
        still()
        UIView.animate(withDuration: 0.7, delay: 0, options: [.repeat, .autoreverse, .allowUserInteraction]) { self.box.frame.origin.y = 600 }
        show("animating", after: 0)
    }

    func calm() {
        still()
        show("calmed", after: 0)
    }

    /// Stops the square and puts it back: animating it to where it already is
    /// would move nothing.
    func still() {
        box.layer.removeAllAnimations()
        box.frame.origin.y = 100
    }
}

/// The screen `push` slides in.
final class Detail: UIViewController {
    var back: () -> Void = {}

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .systemBackground
        let label = UILabel()
        label.text = "detail"
        label.accessibilityIdentifier = "detail"
        label.isAccessibilityElement = true
        let button = UIButton(type: .system, primaryAction: UIAction(title: "back") { [weak self] _ in self?.back() })
        button.accessibilityIdentifier = "back"
        let column = UIStackView(arrangedSubviews: [label, button])
        column.axis = .vertical
        column.spacing = 12
        column.alignment = .leading
        view.addSubview(column)
        column.translatesAutoresizingMaskIntoConstraints = false
        column.leadingAnchor.constraint(equalTo: view.leadingAnchor, constant: 40).isActive = true
        column.topAnchor.constraint(equalTo: view.topAnchor, constant: 60).isActive = true
    }
}

/// A clock that a program can read in a video (-clock 1): one row of 40 black
/// or white cells across the screen, the wall time in ms in 32 bits and a
/// checksum in 8, for the moment the frame is displayed. It is one view
/// without accessibility content, so a screen read does not see it change.
final class Clock: UIView {
    static let cells = 40
    private var bits: [CALayer] = []

    override init(frame: CGRect) {
        super.init(frame: frame)
        isUserInteractionEnabled = false
        accessibilityElementsHidden = true
        for _ in 0..<Clock.cells {
            let cell = CALayer()
            layer.addSublayer(cell)
            bits.append(cell)
        }
        CADisplayLink(target: self, selector: #selector(tick)).add(to: .main, forMode: .common)
    }

    required init?(coder _: NSCoder) { nil }

    @objc func tick(_ link: CADisplayLink) {
        let shown = Date().timeIntervalSince1970 + link.targetTimestamp - CACurrentMediaTime()
        let ms = UInt32(truncatingIfNeeded: Int64(shown * 1000))
        let sum = UInt8(truncatingIfNeeded: ms ^ (ms >> 8) ^ (ms >> 16) ^ (ms >> 24)) ^ 0xA5
        let value = UInt64(ms) << 8 | UInt64(sum)
        let width = bounds.width / CGFloat(Clock.cells)
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        for (index, cell) in bits.enumerated() {
            cell.frame = CGRect(x: CGFloat(index) * width, y: 0, width: width, height: bounds.height)
            cell.backgroundColor = (value >> UInt64(Clock.cells - 1 - index) & 1 == 1 ? UIColor.white : UIColor.black).cgColor
        }
        CATransaction.commit()
    }
}

final class Scene: UIResponder, UIWindowSceneDelegate {
    var window: UIWindow?
    func scene(_ s: UIScene, willConnectTo _: UISceneSession, options _: UIScene.ConnectionOptions) {
        guard let ws = s as? UIWindowScene else { return }
        window = UIWindow(windowScene: ws)
        // The bar stays hidden, so the first screen looks as it would alone.
        let navigation = UINavigationController(rootViewController: Home())
        navigation.isNavigationBarHidden = true
        window?.rootViewController = navigation
        window?.makeKeyAndVisible()
        if let window, UserDefaults.standard.bool(forKey: "clock") {
            // Three cells above the bottom edge, one cell high.
            let cell = window.bounds.width / CGFloat(Clock.cells)
            window.addSubview(Clock(frame: CGRect(x: 0, y: window.bounds.height - 3 * cell, width: window.bounds.width, height: cell)))
        }
    }
}

final class AppDelegate: UIResponder, UIApplicationDelegate {
    func application(_ a: UIApplication, configurationForConnecting c: UISceneSession, options: UIScene.ConnectionOptions) -> UISceneConfiguration {
        let conf = UISceneConfiguration(name: nil, sessionRole: c.role)
        conf.delegateClass = Scene.self
        return conf
    }
}

// Launch arguments or defaults: -launchBlock 6 stops the main thread for 6 s
// before the first screen, -launchCrash 0.5 crashes that long after the start,
// -clock 1 shows a clock that scripts/device-timing-calibration reads.
let launchCrash = UserDefaults.standard.double(forKey: "launchCrash")
if launchCrash > 0 { DispatchQueue.global().asyncAfter(deadline: .now() + launchCrash) { fatalError("fixture crash at launch") } }
Thread.sleep(forTimeInterval: UserDefaults.standard.double(forKey: "launchBlock"))

UIApplicationMain(CommandLine.argc, CommandLine.unsafeArgv, nil, NSStringFromClass(AppDelegate.self))
