#ifndef FROM_MAKE
#error "compiled without the Makefile flags"
#endif
#include "answer.h"

int main(void) { return answer() - 42; }
