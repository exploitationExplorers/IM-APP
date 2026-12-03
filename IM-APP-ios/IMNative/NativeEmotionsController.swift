import UIKit
import PhotosUI
import IMCore
import UniformTypeIdentifiers
import ImageIO

struct NativeSticker: Decodable { let id: String; let fileId: String?; let url: String; let createdAt: String }

@MainActor
final class NativeEmotionsController: UICollectionViewController, PHPickerViewControllerDelegate {
    private let context: NativeBusinessContext; private var items: [NativeSticker] = []; private var selected = Set<String>(); private var editingItems = false; private var loading = false
    private let onSelected: ((NativeSticker) -> Void)?
    private var beginUpload: Bool
    init(context: NativeBusinessContext, beginUpload: Bool = false, onSelected: ((NativeSticker) -> Void)? = nil) {
        self.context = context; self.onSelected = onSelected; self.beginUpload = beginUpload
        let layout = UICollectionViewFlowLayout(); layout.minimumInteritemSpacing = 12; layout.minimumLineSpacing = 12; layout.sectionInset = UIEdgeInsets(top: 16, left: 16, bottom: 16, right: 16)
        super.init(collectionViewLayout: layout); title = "我的表情"
    }
    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }
    override func viewDidLoad() {
        super.viewDidLoad(); collectionView.backgroundColor = NativeUITheme.surface; collectionView.register(NativeStickerCell.self, forCellWithReuseIdentifier: "sticker")
        navigationItem.rightBarButtonItems = [UIBarButtonItem(title: "编辑", style: .plain, target: self, action: #selector(toggleEdit)), UIBarButtonItem(barButtonSystemItem: .add, target: self, action: #selector(upload))]
        collectionView.refreshControl = UIRefreshControl(); collectionView.refreshControl?.addTarget(self, action: #selector(reload), for: .valueChanged); reload()
    }
    override func viewWillAppear(_ animated: Bool) { super.viewWillAppear(animated); navigationController?.setNavigationBarHidden(false, animated: animated) }
    override func viewDidAppear(_ animated: Bool) { super.viewDidAppear(animated); if beginUpload { beginUpload = false; var config = PHPickerConfiguration(); config.filter = .images; config.selectionLimit = 9; let picker = PHPickerViewController(configuration: config); picker.delegate = self; present(picker, animated: true) } }
    override func viewDidLayoutSubviews() { super.viewDidLayoutSubviews(); let edge = max(50, (view.bounds.width - 68) / 4); (collectionViewLayout as? UICollectionViewFlowLayout)?.itemSize = CGSize(width: edge, height: edge) }
    @objc private func reload() { guard !loading else { return }; loading = true; Task { defer { loading = false; collectionView.refreshControl?.endRefreshing() }; do { items = try await context.request("stickers", query: [URLQueryItem(name: "page", value: "1"), URLQueryItem(name: "size", value: "100")]); collectionView.reloadData() } catch { showNativeNotice(error.localizedDescription) } } }
    @objc private func toggleEdit() {
        if editingItems, !selected.isEmpty {
            let alert = UIAlertController(title: "删除表情", message: "确认删除选中的 \(selected.count) 个表情？", preferredStyle: .alert)
            alert.addAction(UIAlertAction(title: "取消", style: .cancel)); alert.addAction(UIAlertAction(title: "删除", style: .destructive) { [weak self] _ in guard let self = self else { return }; Task { do { try await self.context.change("stickers/delete", body: ["stickerIds": .array(self.selected.sorted().map(JSONValue.string))]); self.selected = []; self.editingItems = false; self.navigationItem.rightBarButtonItems?.first?.title = "编辑"; self.reload() } catch { self.showNativeNotice(error.localizedDescription) } } }); present(alert, animated: true); return
        }
        editingItems.toggle(); selected = []; navigationItem.rightBarButtonItems?.first?.title = editingItems ? "完成" : "编辑"; collectionView.reloadData()
    }
    @objc private func upload() { guard !loading, !editingItems else { return }; var config = PHPickerConfiguration(); config.filter = .images; config.selectionLimit = 9; let picker = PHPickerViewController(configuration: config); picker.delegate = self; present(picker, animated: true) }
    func picker(_ picker: PHPickerViewController, didFinishPicking results: [PHPickerResult]) {
        picker.dismiss(animated: true)
        for item in results {
            item.itemProvider.loadFileRepresentation(forTypeIdentifier: UTType.image.identifier) { [weak self] url, error in
                guard let url = url else { Task { @MainActor in self?.showNativeNotice(error?.localizedDescription ?? "无法读取图片。") }; return }
                do {
                    let size = (try FileManager.default.attributesOfItem(atPath: url.path)[.size] as? NSNumber)?.intValue ?? Int.max
                    guard size <= 20 * 1024 * 1024, let source = CGImageSourceCreateWithURL(url as CFURL, nil), let raw = CGImageSourceGetType(source) as String?, let type = UTType(raw), type.conforms(to: .image) else { throw APIError.business(code: -1, message: "请选择 20 MB 以内的图片。") }
                    let data = try Data(contentsOf: url, options: .mappedIfSafe), mime = type.preferredMIMEType ?? "image/png", ext = type.preferredFilenameExtension ?? "png"
                    Task { @MainActor [weak self] in guard let self = self else { return }; do { let file = try await self.context.upload(data: data, filename: "sticker." + ext, contentType: mime, purpose: "sticker"); try await self.context.change("stickers", body: ["fileId": .string(file.id)]); self.reload() } catch { self.showNativeNotice(error.localizedDescription) } }
                } catch { Task { @MainActor in self?.showNativeNotice(error.localizedDescription) } }
            }
        }
    }
    override func collectionView(_ collectionView: UICollectionView, numberOfItemsInSection section: Int) -> Int { items.count }
    override func collectionView(_ collectionView: UICollectionView, cellForItemAt indexPath: IndexPath) -> UICollectionViewCell {
        let cell = collectionView.dequeueReusableCell(withReuseIdentifier: "sticker", for: indexPath) as! NativeStickerCell; let item = items[indexPath.item]
        cell.image.load(item.url, policy: context.media, variant: .list); cell.layer.borderColor = NativeUITheme.primary.cgColor; cell.layer.borderWidth = selected.contains(item.id) ? 2 : 0; return cell
    }
    override func collectionView(_ collectionView: UICollectionView, didSelectItemAt indexPath: IndexPath) {
        let item = items[indexPath.item]
        if editingItems { if selected.contains(item.id) { selected.remove(item.id) } else { selected.insert(item.id) }; navigationItem.rightBarButtonItems?.first?.title = selected.isEmpty ? "完成" : "删除（\(selected.count)）"; collectionView.reloadItems(at: [indexPath]) }
        else if let selected = onSelected { navigationController?.popViewController(animated: true); selected(item) }
        else { navigationController?.pushViewController(NativeImagePreviewController(url: item.url, policy: context.media, allImages: items.map(\.url)), animated: true) }
    }
}

private final class NativeStickerCell: UICollectionViewCell {
    let image = NativeRemoteImageView()
    override init(frame: CGRect) { super.init(frame: frame); image.contentMode = .scaleAspectFit; contentView.addSubview(image) }
    required init?(coder: NSCoder) { fatalError("不使用 Storyboard") }
    override func layoutSubviews() { super.layoutSubviews(); image.frame = contentView.bounds.insetBy(dx: 4, dy: 4) }
    override func prepareForReuse() { super.prepareForReuse(); image.cancel() }
}
