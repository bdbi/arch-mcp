//go:build linux && libalpm

package alpm

/*
#cgo pkg-config: libalpm
#include <alpm.h>
#include <stdlib.h>
#include <string.h>

static void refuse_question(void *ctx, alpm_question_t *question) {
	*(int *)ctx = 1;
	question->any.answer = 0;
}

static int set_question_policy(alpm_handle_t *handle, int *asked) {
	return alpm_option_set_questioncb(handle, refuse_question, asked);
}

static int valid_repository_files(alpm_handle_t *handle) {
	for (alpm_list_t *repo = alpm_get_syncdbs(handle); repo; repo = repo->next) {
		for (alpm_list_t *item = alpm_db_get_pkgcache(repo->data); item; item = item->next) {
			const char *file = alpm_pkg_get_filename(item->data);
			if (!file || !file[0] || strchr(file, '/') || !strcmp(file, ".") || !strcmp(file, "..")) {
				return 0;
			}
		}
	}
	return 1;
}

static int prepare_or_commit(alpm_handle_t *handle, int commit) {
	alpm_list_t *data = NULL;
	int status = commit ? alpm_trans_commit(handle, &data) : alpm_trans_prepare(handle, &data);
	if (status != 0) {
		switch (alpm_errno(handle)) {
		case ALPM_ERR_UNSATISFIED_DEPS: alpm_list_free_inner(data, (alpm_list_fn_free)alpm_depmissing_free); break;
		case ALPM_ERR_CONFLICTING_DEPS: alpm_list_free_inner(data, (alpm_list_fn_free)alpm_conflict_free); break;
		case ALPM_ERR_FILE_CONFLICTS: alpm_list_free_inner(data, (alpm_list_fn_free)alpm_fileconflict_free); break;
		case ALPM_ERR_PKG_INVALID_ARCH:
		case ALPM_ERR_PKG_INVALID:
		case ALPM_ERR_PKG_INVALID_SIG:
		case ALPM_ERR_PKG_INVALID_CHECKSUM: alpm_list_free_inner(data, free); break;
		default: break;
		}
	}
	alpm_list_free(data);
	return status;
}

static int apply_string(alpm_handle_t *h, const char *key, const char *value) {
	if (!strcmp(key, "CacheDir")) return alpm_option_add_cachedir(h, value);
	if (!strcmp(key, "HookDir")) return alpm_option_add_hookdir(h, value);
	if (!strcmp(key, "GPGDir")) return alpm_option_set_gpgdir(h, value);
	if (!strcmp(key, "LogFile")) return alpm_option_set_logfile(h, value);
	if (!strcmp(key, "DownloadUser")) return alpm_option_set_sandboxuser(h, value);
	if (!strcmp(key, "Architecture")) return alpm_option_add_architecture(h, value);
	if (!strcmp(key, "IgnorePkg")) return alpm_option_add_ignorepkg(h, value);
	if (!strcmp(key, "IgnoreGroup")) return alpm_option_add_ignoregroup(h, value);
	if (!strcmp(key, "NoUpgrade")) return alpm_option_add_noupgrade(h, value);
	if (!strcmp(key, "NoExtract")) return alpm_option_add_noextract(h, value);
	return -1;
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/cgo"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"arch-mcp/internal/install"
	"arch-mcp/internal/pkgname"
)

type Manager struct {
	gate   chan struct{}
	gpgDir string
}

func NewManager() *Manager {
	return &Manager{gate: make(chan struct{}, 1)}
}

func readConfig(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/pacman-conf", "--config", "/etc/pacman.conf")
	cmd.Env = []string{"PATH=/usr/bin", "LC_ALL=C"}
	return cmd.Output()
}

type transaction struct {
	handle      *C.alpm_handle_t
	asked       *C.int
	plan        install.Plan
	unlock      func()
	active      bool
	xfer        []string
	fetchHandle cgo.Handle
}

func (manager *Manager) Prepare(ctx context.Context, name string) (install.Plan, error) {
	tx, err := manager.prepare(ctx, name, "", C.ALPM_TRANS_FLAG_NOLOCK, false)
	if err != nil {
		return install.Plan{}, err
	}
	defer tx.Close()
	return tx.Plan(), nil
}

func (manager *Manager) PrepareLocked(ctx context.Context, name string) (install.Transaction, error) {
	return manager.prepare(ctx, name, "", 0, false)
}

func (manager *Manager) PrepareLocalLocked(ctx context.Context, name, path string) (install.Transaction, error) {
	if path == "" {
		return nil, errors.New("missing local package path")
	}
	return manager.prepare(ctx, name, path, 0, false)
}

func (manager *Manager) PreviewLocal(name, path string) (install.Plan, error) {
	if !pkgname.Valid(name) || !filepath.IsAbs(path) {
		return install.Plan{}, errors.New("invalid AUR preview arguments")
	}
	tx, err := manager.prepare(context.Background(), name, path, C.ALPM_TRANS_FLAG_NOLOCK, false)
	if err != nil {
		return install.Plan{}, err
	}
	defer tx.Close()
	return tx.Plan(), nil
}

func (manager *Manager) LocalStatus(ctx context.Context, name string) (install.Plan, error) {
	tx, err := manager.prepare(ctx, name, "", C.ALPM_TRANS_FLAG_NOLOCK, true)
	if err != nil {
		return install.Plan{}, err
	}
	defer tx.Close()
	return tx.Plan(), nil
}

func (manager *Manager) prepare(ctx context.Context, name, localPath string, flags C.int, lookupOnly bool) (_ *transaction, err error) {
	select {
	case manager.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	tx := &transaction{unlock: func() { <-manager.gate }}
	defer func() {
		if err != nil {
			_ = tx.Close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := readConfig(ctx)
	if err != nil {
		return nil, errors.New("could not read the pacman configuration")
	}
	if localPath != "" && flags == C.ALPM_TRANS_FLAG_NOLOCK && len(data) > 1<<20 {
		return nil, errors.New("pacman configuration exceeds the AUR preview limit")
	}
	config, err := parseConfiguration(data)
	if err != nil {
		return nil, err
	}
	gpgDir := readSetting(config.options, "GPGDir")
	if !filepath.IsAbs(gpgDir) {
		return nil, errors.New("pacman configuration must specify an absolute GPGDir")
	}
	gpgDir = filepath.Clean(gpgDir)
	if manager.gpgDir != "" && manager.gpgDir != gpgDir {
		return nil, errors.New("pacman GPGDir changed; restart the installation helper")
	}
	if err := tx.open(config); err != nil {
		return nil, err
	}
	// libalpm initializes GPGME's keyring path once per process.
	manager.gpgDir = gpgDir
	if lookupOnly {
		targetName := C.CString(name)
		defer C.free(unsafe.Pointer(targetName))
		tx.recordInstalled(targetName)
		return tx, nil
	}
	if C.alpm_trans_init(tx.handle, flags) != 0 {
		return nil, tx.error("start")
	}
	tx.active = true
	if err := tx.preparePackage(name, localPath); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return tx, nil
}

func (tx *transaction) open(config configuration) error {
	versionFile, err := os.Stat(filepath.Join(config.dbPath(), "local", "ALPM_DB_VERSION"))
	if err != nil || !versionFile.Mode().IsRegular() {
		return errors.New("local pacman database must already be initialized")
	}
	root, database := C.CString(config.root()), C.CString(config.dbPath())
	defer C.free(unsafe.Pointer(root))
	defer C.free(unsafe.Pointer(database))
	var status C.alpm_errno_t
	tx.handle = C.alpm_initialize(root, database, &status)
	if tx.handle == nil {
		return fmt.Errorf("could not open pacman database: %s", C.GoString(C.alpm_strerror(status)))
	}
	tx.asked = (*C.int)(C.calloc(1, C.size_t(C.sizeof_int)))
	if tx.asked == nil || C.set_question_policy(tx.handle, tx.asked) != 0 {
		return errors.New("could not configure package manager questions")
	}
	level, err := signatureFlags(config.options, "SigLevel", C.ALPM_SIG_PACKAGE|C.ALPM_SIG_DATABASE)
	if err != nil {
		return err
	}
	if C.alpm_option_set_default_siglevel(tx.handle, C.int(level)) != 0 {
		return tx.error("configure signatures")
	}
	localSignatures, err := signatureFlags(config.options, "LocalFileSigLevel", level)
	if err != nil {
		return err
	}
	if C.alpm_option_set_local_file_siglevel(tx.handle, C.int(localSignatures)) != 0 {
		return tx.error("configure local file signatures")
	}
	remoteSignatures, err := signatureFlags(config.options, "RemoteFileSigLevel", level)
	if err != nil {
		return err
	}
	if C.alpm_option_set_remote_file_siglevel(tx.handle, C.int(remoteSignatures)) != 0 {
		return tx.error("configure remote file signatures")
	}
	for _, option := range config.options {
		if err := tx.applyOption(option); err != nil {
			return err
		}
	}
	for _, repo := range config.repos {
		if err := tx.registerRepository(repo, level); err != nil {
			return err
		}
	}
	return nil
}

func (tx *transaction) applyOption(option setting) error {
	switch option.key {
	case "RootDir", "DBPath", "SigLevel", "LocalFileSigLevel", "RemoteFileSigLevel",
		"HoldPkg", "CleanMethod", "Color", "VerbosePkgLists", "ILoveCandy", "NoProgressBar":
		return nil
	case "XferCommand":
		args, err := splitXferCommand(option.value)
		if err != nil {
			return err
		}
		tx.xfer = args
	case "UseSyslog":
		if C.alpm_option_set_usesyslog(tx.handle, 1) != 0 {
			return tx.error("configure syslog")
		}
	case "DisableDownloadTimeout":
		if C.alpm_option_set_disable_dl_timeout(tx.handle, 1) != 0 {
			return tx.error("configure download timeout")
		}
	case "CheckSpace":
		if C.alpm_option_set_checkspace(tx.handle, 1) != 0 {
			return tx.error("configure disk space check")
		}
	case "DisableSandboxFilesystem":
		if C.alpm_option_set_disable_sandbox_filesystem(tx.handle, 1) != 0 {
			return tx.error("configure download filesystem sandbox")
		}
	case "DisableSandboxSyscalls":
		if C.alpm_option_set_disable_sandbox_syscalls(tx.handle, 1) != 0 {
			return tx.error("configure download syscall sandbox")
		}
	case "ParallelDownloads":
		downloads, err := strconv.ParseUint(option.value, 10, 32)
		if err != nil || downloads == 0 || C.alpm_option_set_parallel_downloads(tx.handle, C.uint(downloads)) != 0 {
			return errors.New("invalid pacman ParallelDownloads setting")
		}
	case "CacheDir", "HookDir", "GPGDir", "LogFile", "DownloadUser", "Architecture",
		"IgnorePkg", "IgnoreGroup", "NoUpgrade", "NoExtract":
		key, value := C.CString(option.key), C.CString(option.value)
		defer C.free(unsafe.Pointer(key))
		defer C.free(unsafe.Pointer(value))
		if C.apply_string(tx.handle, key, value) != 0 {
			return tx.error("apply pacman option")
		}
	default:
		return fmt.Errorf("unsupported pacman option %q in [options]", option.key)
	}
	return nil
}

func (tx *transaction) registerRepository(repo repository, defaults int) error {
	signatures, err := signatureFlags(repo.settings, "SigLevel", defaults)
	if err != nil {
		return err
	}
	name := C.CString(repo.name)
	defer C.free(unsafe.Pointer(name))
	db := C.alpm_register_syncdb(tx.handle, name, C.int(signatures))
	if db == nil {
		return tx.error("register repository")
	}
	var usage C.int
	for _, option := range repo.settings {
		switch option.key {
		case "SigLevel":
			continue
		case "Usage":
			flags, err := repositoryUsage(option.value)
			if err != nil {
				return err
			}
			usage |= flags
		case "Server", "CacheServer":
			if err := tx.addServer(db, option); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported pacman option %q in [%s]", option.key, repo.name)
		}
	}
	if usage != 0 && C.alpm_db_set_usage(db, usage) != 0 {
		return tx.error("set repository usage")
	}
	return nil
}

func (tx *transaction) addServer(db *C.alpm_db_t, option setting) error {
	value := C.CString(option.value)
	defer C.free(unsafe.Pointer(value))
	var result C.int
	if option.key == "CacheServer" {
		result = C.alpm_db_add_cache_server(db, value)
	} else {
		result = C.alpm_db_add_server(db, value)
	}
	if result != 0 {
		return tx.error("register repository server")
	}
	return nil
}

func repositoryUsage(value string) (C.int, error) {
	var usage C.int
	for _, word := range strings.Fields(value) {
		switch word {
		case "All":
			usage |= C.ALPM_DB_USAGE_ALL
		case "Sync":
			usage |= C.ALPM_DB_USAGE_SYNC
		case "Search":
			usage |= C.ALPM_DB_USAGE_SEARCH
		case "Install":
			usage |= C.ALPM_DB_USAGE_INSTALL
		case "Upgrade":
			usage |= C.ALPM_DB_USAGE_UPGRADE
		default:
			return 0, errors.New("invalid repository Usage")
		}
	}
	return usage, nil
}

func (tx *transaction) recordInstalled(targetName *C.char) bool {
	local := C.alpm_get_localdb(tx.handle)
	if installed := C.alpm_db_get_pkg(local, targetName); installed != nil {
		tx.plan.Target = describePackage(installed)
		tx.plan.AlreadyInstalled = true
		return true
	}
	return false
}

func (tx *transaction) preparePackage(name, localPath string) error {
	targetName := C.CString(name)
	defer C.free(unsafe.Pointer(targetName))
	if tx.recordInstalled(targetName) {
		return nil
	}
	if C.valid_repository_files(tx.handle) == 0 {
		return errors.New("invalid package filename in repository database")
	}
	target, err := tx.addTarget(name, targetName, localPath)
	if err != nil {
		return err
	}
	if C.prepare_or_commit(tx.handle, 0) != 0 {
		switch C.alpm_errno(tx.handle) {
		case C.ALPM_ERR_UNSATISFIED_DEPS, C.ALPM_ERR_CONFLICTING_DEPS, C.ALPM_ERR_PKG_INVALID_ARCH:
			return fmt.Errorf("%w: %v", install.ErrPlanInvalidated, tx.error("prepare"))
		default:
			return tx.error("prepare")
		}
	}
	if *tx.asked != 0 || C.alpm_trans_get_remove(tx.handle) != nil {
		return fmt.Errorf("%w: installation requires an interactive package choice or removal", install.ErrPlanInvalidated)
	}
	tx.plan.Target = describePackage(target)
	local := C.alpm_get_localdb(tx.handle)
	for item := C.alpm_trans_get_add(tx.handle); item != nil; item = item.next {
		pkg := (*C.alpm_pkg_t)(item.data)
		if C.alpm_db_get_pkg(local, C.alpm_pkg_get_name(pkg)) != nil {
			return fmt.Errorf("%w: installation requires updating a package that is already installed", install.ErrPlanInvalidated)
		}
		entry := describePackage(pkg)
		origin := C.alpm_pkg_get_origin(pkg)
		if localPath != "" && pkg == target {
			if origin != C.ALPM_PKG_FROM_FILE {
				return errors.New("expected a local AUR package")
			}
		} else if origin != C.ALPM_PKG_FROM_SYNCDB || C.alpm_pkg_get_db(pkg) == nil {
			return errors.New("expected a package from a configured repository")
		}
		if !validMetadata(entry) {
			return errors.New("invalid package metadata in transaction")
		}
		tx.plan.Additions = append(tx.plan.Additions, entry)
	}
	slices.SortFunc(tx.plan.Additions, func(a, b install.Package) int { return strings.Compare(a.Name, b.Name) })
	return nil
}

func (tx *transaction) addTarget(name string, targetName *C.char, localPath string) (*C.alpm_pkg_t, error) {
	if localPath == "" {
		target := tx.findTarget(targetName)
		if target == nil {
			return nil, fmt.Errorf("%w: package not found in configured repositories", install.ErrPlanInvalidated)
		}
		if C.alpm_add_pkg(tx.handle, target) != 0 {
			return nil, tx.error("prepare")
		}
		return target, nil
	}
	file := C.CString(localPath)
	defer C.free(unsafe.Pointer(file))
	var target *C.alpm_pkg_t
	if C.alpm_pkg_load(tx.handle, file, 1, C.alpm_option_get_local_file_siglevel(tx.handle), &target) != 0 {
		return nil, tx.error("load local package")
	}
	if C.GoString(C.alpm_pkg_get_name(target)) != name {
		C.alpm_pkg_free(target)
		return nil, errors.New("local package name does not match the requested AUR package")
	}
	if C.alpm_add_pkg(tx.handle, target) != 0 {
		C.alpm_pkg_free(target)
		return nil, tx.error("prepare local package")
	}
	return target, nil
}

func (tx *transaction) findTarget(name *C.char) *C.alpm_pkg_t {
	for item := C.alpm_get_syncdbs(tx.handle); item != nil; item = item.next {
		db := (*C.alpm_db_t)(item.data)
		var usage C.int
		if C.alpm_db_get_usage(db, &usage) == 0 && usage&C.ALPM_DB_USAGE_INSTALL != 0 {
			if pkg := C.alpm_db_get_pkg(db, name); pkg != nil {
				return pkg
			}
		}
	}
	return nil
}

func describePackage(pkg *C.alpm_pkg_t) install.Package {
	repository := "aur"
	if db := C.alpm_pkg_get_db(pkg); db != nil {
		repository = C.GoString(C.alpm_db_get_name(db))
	}
	return install.Package{
		Name:         C.GoString(C.alpm_pkg_get_name(pkg)),
		Version:      C.GoString(C.alpm_pkg_get_version(pkg)),
		Repository:   repository,
		Architecture: C.GoString(C.alpm_pkg_get_arch(pkg)),
	}
}

func validMetadata(pkg install.Package) bool {
	return pkgname.Valid(pkg.Name) && pkg.Architecture != "" && utf8.ValidString(pkg.Architecture) && utf8.ValidString(pkg.Version) &&
		pkg.Repository != "" && utf8.ValidString(pkg.Repository) &&
		pkg.Version != "" && strings.IndexFunc(pkg.Version+pkg.Architecture+pkg.Repository, unicode.IsControl) == -1
}

func (tx *transaction) Plan() install.Plan { return tx.plan }

func (tx *transaction) Commit() error {
	if tx.xfer != nil {
		if err := tx.enableXfer(); err != nil {
			return err
		}
	}
	if C.prepare_or_commit(tx.handle, 1) != 0 {
		return tx.error("commit")
	}
	return nil
}

func (tx *transaction) Close() error {
	if tx.active {
		C.alpm_trans_release(tx.handle)
	}
	if tx.handle != nil {
		C.alpm_release(tx.handle)
	}
	if tx.fetchHandle != 0 {
		tx.fetchHandle.Delete()
	}
	C.free(unsafe.Pointer(tx.asked))
	tx.unlock()
	return nil
}

func (tx *transaction) error(operation string) error {
	return fmt.Errorf("could not %s package transaction: %s", operation, C.GoString(C.alpm_strerror(C.alpm_errno(tx.handle))))
}
