# The build writes version.h, so a tree never built lacks it.
app: main.c version.h
	$(CC) -o $@ main.c

version.h:
	echo '#define VERSION 1' > version.h
