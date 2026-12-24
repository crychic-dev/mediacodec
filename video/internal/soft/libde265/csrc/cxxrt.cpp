// SPDX-License-Identifier: Apache-2.0 WITH LLVM-exception
// The out-of-line pieces of libc++ 22 that its headers name, which this build
// does not link from libc++'s compiled library: the reference counts of
// shared_ptr (after libc++'s src/memory.cpp), the members of std::string the
// headers declare extern (as src/string.cpp instantiates them) and the
// failure of a library check.
#include <__verbose_abort>
#include <memory>
#include <string>
#include <typeinfo>

_LIBCPP_BEGIN_NAMESPACE_STD

void __libcpp_verbose_abort(const char *, ...) noexcept { __builtin_trap(); }

__shared_count::~__shared_count() {}

__shared_weak_count::~__shared_weak_count() {}

void __shared_weak_count::__release_weak() noexcept {
	// The last weak owner need not write the count: nobody else can see it.
	if (__atomic_load_n(&__shared_weak_owners_, __ATOMIC_ACQUIRE) == 0 ||
	    __atomic_add_fetch(&__shared_weak_owners_, -1, __ATOMIC_ACQ_REL) == -1)
		__on_zero_shared_weak();
}

__shared_weak_count *__shared_weak_count::lock() noexcept {
	long owners = __atomic_load_n(&__shared_owners_, __ATOMIC_RELAXED);
	while (owners != -1)
		if (__atomic_compare_exchange_n(&__shared_owners_, &owners, owners + 1, false, __ATOMIC_ACQ_REL,
		                                __ATOMIC_RELAXED))
			return this;
	return nullptr;
}

// Without RTTI no deleter can be asked for by type.
const void *__shared_weak_count::__get_deleter(const type_info &) const noexcept { return nullptr; }

#define GOASM_INSTANTIATE(...) template __VA_ARGS__;
_LIBCPP_STRING_V1_EXTERN_TEMPLATE_LIST(GOASM_INSTANTIATE, char)

_LIBCPP_END_NAMESPACE_STD
