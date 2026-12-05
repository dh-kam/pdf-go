package renderer

import (
	"fmt"
	"math"
	"strings"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

// Poppler bezier approximation constant for quarter circle (Annot.cc).
const annotationBezierCircle = 0.55228475

// Standard Poppler Text annotation icon appearance streams (Annot.cc:2419-2716).
const (
	annotationTextNoteAppearance = "3.602 24 m 20.398 24 l 22.387 24 24 22.387 24 20.398 c 24 3.602 l 24\n" +
		"1.613 22.387 0 20.398 0 c 3.602 0 l 1.613 0 0 1.613 0 3.602 c 0 20.398\n" +
		"l 0 22.387 1.613 24 3.602 24 c h\n" +
		"3.602 24 m f\n" +
		"0.533333 0.541176 0.521569 RG 2 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 9 18 m 4 18 l 4 7 4 4 6 3 c 20 3 l 18 4 18 7 18 18 c 17 18 l S\n" +
		"1.5 w\n" +
		"0 j\n" +
		"10 16 m 14 21 l S\n" +
		"1.85625 w\n" +
		"1 j\n" +
		"15.07 20.523 m 15.07 19.672 14.379 18.977 13.523 18.977 c 12.672 18.977\n" +
		"11.977 19.672 11.977 20.523 c 11.977 21.379 12.672 22.07 13.523 22.07 c\n" +
		"14.379 22.07 15.07 21.379 15.07 20.523 c h\n" +
		"15.07 20.523 m S\n" +
		"1 w\n" +
		"0 j\n" +
		"6.5 13.5 m 15.5 13.5 l S\n" +
		"6.5 10.5 m 13.5 10.5 l S\n" +
		"6.801 7.5 m 15.5 7.5 l S\n" +
		"0.729412 0.741176 0.713725 RG 2 w\n" +
		"1 j\n" +
		"9 19 m 4 19 l 4 8 4 5 6 4 c 20 4 l 18 5 18 8 18 19 c 17 19 l S\n" +
		"1.5 w\n" +
		"0 j\n" +
		"10 17 m 14 22 l S\n" +
		"1.85625 w\n" +
		"1 j\n" +
		"15.07 21.523 m 15.07 20.672 14.379 19.977 13.523 19.977 c 12.672 19.977\n" +
		"11.977 20.672 11.977 21.523 c 11.977 22.379 12.672 23.07 13.523 23.07 c\n" +
		"14.379 23.07 15.07 22.379 15.07 21.523 c h\n" +
		"15.07 21.523 m S\n" +
		"1 w\n" +
		"0 j\n" +
		"6.5 14.5 m 15.5 14.5 l S\n" +
		"6.5 11.5 m 13.5 11.5 l S\n" +
		"6.801 8.5 m 15.5 8.5 l S\n"

	annotationTextCommentAppearance = "4.301 23 m 19.699 23 l 21.523 23 23 21.523 23 19.699 c 23 4.301 l 23\n" +
		"2.477 21.523 1 19.699 1 c 4.301 1 l 2.477 1 1 2.477 1 4.301 c 1 19.699\n" +
		"l 1 21.523 2.477 23 4.301 23 c h\n" +
		"4.301 23 m f\n" +
		"0.533333 0.541176 0.521569 RG 2 w\n" +
		"0 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 8 20 m 16 20 l 18.363 20 20 18.215 20 16 c 20 13 l 20 10.785 18.363 9\n" +
		"16 9 c 13 9 l 8 3 l 8 9 l 8 9 l 5.637 9 4 10.785 4 13 c 4 16 l 4 18.215\n" +
		"5.637 20 8 20 c h\n" +
		"8 20 m S\n" +
		"0.729412 0.741176 0.713725 RG 8 21 m 16 21 l 18.363 21 20 19.215 20 17\n" +
		"c 20 14 l 20 11.785 18.363 10\n" +
		"16 10 c 13 10 l 8 4 l 8 10 l 8 10 l 5.637 10 4 11.785 4 14 c 4 17 l 4\n" +
		"19.215 5.637 21 8 21 c h\n" +
		"8 21 m S\n"

	annotationTextKeyAppearance = "4.301 23 m 19.699 23 l 21.523 23 23 21.523 23 19.699 c 23 4.301 l 23\n" +
		"2.477 21.523 1 19.699 1 c 4.301 1 l 2.477 1 1 2.477 1 4.301 c 1 19.699\n" +
		"l 1 21.523 2.477 23 4.301 23 c h\n" +
		"4.301 23 m f\n" +
		"0.533333 0.541176 0.521569 RG 2 w\n" +
		"1 J\n" +
		"0 j\n" +
		"[] 0.0 d\n" +
		"4 M 11.895 18.754 m 13.926 20.625 17.09 20.496 18.961 18.465 c 20.832\n" +
		"16.434 20.699 13.27 18.668 11.398 c 17.164 10.016 15.043 9.746 13.281\n" +
		"10.516 c 12.473 9.324 l 11.281 10.078 l 9.547 8.664 l 9.008 6.496 l\n" +
		"7.059 6.059 l 6.34 4.121 l 5.543 3.668 l 3.375 4.207 l 2.938 6.156 l\n" +
		"10.57 13.457 l 9.949 15.277 10.391 17.367 11.895 18.754 c h\n" +
		"11.895 18.754 m S\n" +
		"1.5 w\n" +
		"16.059 15.586 m 16.523 15.078 17.316 15.043 17.824 15.512 c 18.332\n" +
		"15.98 18.363 16.77 17.895 17.277 c 17.43 17.785 16.637 17.816 16.129\n" +
		"17.352 c 15.621 16.883 15.59 16.094 16.059 15.586 c h\n" +
		"16.059 15.586 m S\n" +
		"0.729412 0.741176 0.713725 RG 2 w\n" +
		"11.895 19.754 m 13.926 21.625 17.09 21.496 18.961 19.465 c 20.832\n" +
		"17.434 20.699 14.27 18.668 12.398 c 17.164 11.016 15.043 10.746 13.281\n" +
		"11.516 c 12.473 10.324 l 11.281 11.078 l 9.547 9.664 l 9.008 7.496 l\n" +
		"7.059 7.059 l 6.34 5.121 l 5.543 4.668 l 3.375 5.207 l 2.938 7.156 l\n" +
		"10.57 14.457 l 9.949 16.277 10.391 18.367 11.895 19.754 c h\n" +
		"11.895 19.754 m S\n" +
		"1.5 w\n" +
		"16.059 16.586 m 16.523 16.078 17.316 16.043 17.824 16.512 c 18.332\n" +
		"16.98 18.363 17.77 17.895 18.277 c 17.43 18.785 16.637 18.816 16.129\n" +
		"18.352 c 15.621 17.883 15.59 17.094 16.059 16.586 c h\n" +
		"16.059 16.586 m S\n"

	annotationTextHelpAppearance = "4.301 23 m 19.699 23 l 21.523 23 23 21.523 23 19.699 c 23 4.301 l 23\n" +
		"2.477 21.523 1 19.699 1 c 4.301 1 l 2.477 1 1 2.477 1 4.301 c 1 19.699\n" +
		"l 1 21.523 2.477 23 4.301 23 c h\n" +
		"4.301 23 m f\n" +
		"0.533333 0.541176 0.521569 RG 2.5 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 8.289 16.488 m 8.824 17.828 10.043 18.773 11.473 18.965 c 12.902 19.156\n" +
		"14.328 18.559 15.195 17.406 c 16.062 16.254 16.242 14.723 15.664 13.398\n" +
		"c S\n" +
		"0 j\n" +
		"12 8 m 12 12 16 11 16 15 c S\n" +
		"1.539286 w\n" +
		"1 j\n" +
		"q 1 0 0 -0.999991 0 24 cm\n" +
		"12.684 20.891 m 12.473 21.258 12.004 21.395 11.629 21.196 c 11.254\n" +
		"20.992 11.105 20.531 11.297 20.149 c 11.488 19.77 11.945 19.61 12.332\n" +
		"19.789 c 12.719 19.969 12.891 20.426 12.719 20.817 c S Q\n" +
		"0.729412 0.741176 0.713725 RG 2.5 w\n" +
		"8.289 17.488 m 9.109 19.539 11.438 20.535 13.488 19.711 c 15.539 18.891\n" +
		"16.535 16.562 15.711 14.512 c 15.699 14.473 15.684 14.438 15.664 14.398\n" +
		"c S\n" +
		"0 j\n" +
		"12 9 m 12 13 16 12 16 16 c S\n" +
		"1.539286 w\n" +
		"1 j\n" +
		"q 1 0 0 -0.999991 0 24 cm\n" +
		"12.684 19.891 m 12.473 20.258 12.004 20.395 11.629 20.195 c 11.254\n" +
		"19.992 11.105 19.531 11.297 19.149 c 11.488 18.77 11.945 18.61 12.332\n" +
		"18.789 c 12.719 18.969 12.891 19.426 12.719 19.817 c S Q\n"

	annotationTextNewParagraphAppearance = "4.301 23 m 19.699 23 l 21.523 23 23 21.523 23 19.699 c 23 4.301 l 23\n" +
		"2.477 21.523 1 19.699 1 c 4.301 1 l 2.477 1 1 2.477 1 4.301 c 1 19.699\n" +
		"l 1 21.523 2.477 23 4.301 23 c h\n" +
		"4.301 23 m f\n" +
		"0.533333 0.541176 0.521569 RG 4 w\n" +
		"0 J\n" +
		"2 j\n" +
		"[] 0.0 d\n" +
		"4 M q 1 0 0 -1 0 24 cm\n" +
		"9.211 11.988 m 8.449 12.07 7.711 11.707 7.305 11.059 c 6.898 10.41\n" +
		"6.898 9.59 7.305 8.941 c 7.711 8.293 8.449 7.93 9.211 8.012 c S Q\n" +
		"1.004413 w\n" +
		"1 J\n" +
		"1 j\n" +
		"q 1 0 0 -0.991232 0 24 cm\n" +
		"18.07 11.511 m 15.113 10.014 l 12.199 11.602 l 12.711 8.323 l 10.301\n" +
		"6.045 l 13.574 5.517 l 14.996 2.522 l 16.512 5.474 l 19.801 5.899 l\n" +
		"17.461 8.252 l 18.07 11.511 l h\n" +
		"18.07 11.511 m S Q\n" +
		"2 w\n" +
		"0 j\n" +
		"11 17 m 10 17 l 10 3 l S\n" +
		"14 3 m 14 13 l S\n" +
		"0.729412 0.741176 0.713725 RG 4 w\n" +
		"0 J\n" +
		"2 j\n" +
		"q 1 0 0 -1 0 24 cm\n" +
		"9.211 10.988 m 8.109 11.105 7.125 10.309 7.012 9.211 c 6.895 8.109\n" +
		"7.691 7.125 8.789 7.012 c 8.93 6.996 9.07 6.996 9.211 7.012 c S Q\n" +
		"1.004413 w\n" +
		"1 J\n" +
		"1 j\n" +
		"q 1 0 0 -0.991232 0 24 cm\n" +
		"18.07 10.502 m 15.113 9.005 l 12.199 10.593 l 12.711 7.314 l 10.301\n" +
		"5.036 l 13.574 4.508 l 14.996 1.513 l 16.512 4.465 l 19.801 4.891 l\n" +
		"17.461 7.243 l 18.07 10.502 l h\n" +
		"18.07 10.502 m S Q\n" +
		"2 w\n" +
		"0 j\n" +
		"11 18 m 10 18 l 10 4 l S\n" +
		"14 4 m 14 14 l S\n"

	annotationTextParagraphAppearance = "4.301 23 m 19.699 23 l 21.523 23 23 21.523 23 19.699 c 23 4.301 l 23\n" +
		"2.477 21.523 1 19.699 1 c 4.301 1 l 2.477 1 1 2.477 1 4.301 c 1 19.699\n" +
		"l 1 21.523 2.477 23 4.301 23 c h\n" +
		"4.301 23 m f\n" +
		"0.533333 0.541176 0.521569 RG 2 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 15 3 m 15 18 l 11 18 l 11 3 l S\n" +
		"4 w\n" +
		"q 1 0 0 -1 0 24 cm\n" +
		"9.777 10.988 m 8.746 10.871 7.973 9.988 8 8.949 c 8.027 7.91 8.844\n" +
		"7.066 9.879 7.004 c S Q\n" +
		"0.729412 0.741176 0.713725 RG 2 w\n" +
		"15 4 m 15 19 l 11 19 l 11 4 l S\n" +
		"4 w\n" +
		"q 1 0 0 -1 0 24 cm\n" +
		"9.777 9.988 m 8.746 9.871 7.973 8.988 8 7.949 c 8.027 6.91 8.844 6.066\n" +
		"9.879 6.004 c S Q\n"

	annotationTextInsertAppearance = "4.301 23 m 19.699 23 l 21.523 23 23 21.523 23 19.699 c 23 4.301 l 23\n" +
		"2.477 21.523 1 19.699 1 c 4.301 1 l 2.477 1 1 2.477 1 4.301 c 1 19.699\n" +
		"l 1 21.523 2.477 23 4.301 23 c h\n" +
		"4.301 23 m f\n" +
		"0.533333 0.541176 0.521569 RG 2 w\n" +
		"1 J\n" +
		"0 j\n" +
		"[] 0.0 d\n" +
		"4 M 12 18.012 m 20 18 l S\n" +
		"9 10 m 17 10 l S\n" +
		"12 14.012 m 20 14 l S\n" +
		"12 6.012 m 20 6.012 l S\n" +
		"4 12 m 6 10 l 4 8 l S\n" +
		"4 12 m 4 8 l S\n" +
		"0.729412 0.741176 0.713725 RG 12 19.012 m 20 19 l S\n" +
		"9 11 m 17 11 l S\n" +
		"12 15.012 m 20 15 l S\n" +
		"12 7.012 m 20 7.012 l S\n" +
		"4 13 m 6 11 l 4 9 l S\n" +
		"4 13 m 4 9 l S\n"

	annotationTextCrossAppearance = "4.301 23 m 19.699 23 l 21.523 23 23 21.523 23 19.699 c 23 4.301 l 23\n" +
		"2.477 21.523 1 19.699 1 c 4.301 1 l 2.477 1 1 2.477 1 4.301 c 1 19.699\n" +
		"l 1 21.523 2.477 23 4.301 23 c h\n" +
		"4.301 23 m f\n" +
		"0.533333 0.541176 0.521569 RG 2.5 w\n" +
		"1 J\n" +
		"0 j\n" +
		"[] 0.0 d\n" +
		"4 M 18 5 m 6 17 l S\n" +
		"6 5 m 18 17 l S\n" +
		"0.729412 0.741176 0.713725 RG 18 6 m 6 18 l S\n" +
		"6 6 m 18 18 l S\n"

	annotationTextCircleAppearance = "4.301 23 m 19.699 23 l 21.523 23 23 21.523 23 19.699 c 23 4.301 l 23\n" +
		"2.477 21.523 1 19.699 1 c 4.301 1 l 2.477 1 1 2.477 1 4.301 c 1 19.699\n" +
		"l 1 21.523 2.477 23 4.301 23 c h\n" +
		"4.301 23 m f\n" +
		"0.533333 0.541176 0.521569 RG 2.5 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 19.5 11.5 m 19.5 7.359 16.141 4 12 4 c 7.859 4 4.5 7.359 4.5 11.5 c 4.5\n" +
		"15.641 7.859 19 12 19 c 16.141 19 19.5 15.641 19.5 11.5 c h\n" +
		"19.5 11.5 m S\n" +
		"0.729412 0.741176 0.713725 RG 19.5 12.5 m 19.5 8.359 16.141 5 12 5 c\n" +
		"7.859 5 4.5 8.359 4.5 12.5 c 4.5\n" +
		"16.641 7.859 20 12 20 c 16.141 20 19.5 16.641 19.5 12.5 c h\n" +
		"19.5 12.5 m S\n"

	annotationTextCheckAppearance = "0.8 0.2 0.8 RG 4.0 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 6 12 m 10 8 l S\n" +
		"10 8 m 18 16 l S\n"

	annotationTextStarAppearance = "0.2 0.8 0.6 RG 2.5 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 12 22 m 15.4 15.8 l 22 14.8 l 17 10 l 18.2 3.2 l 12 6.4 l 5.8 3.2 l 7 10 l 2 14.8 l 8.6 15.8 l h\n" +
		"S\n"

	annotationTextRightArrowAppearance = "0.533333 0.541176 0.521569 RG 2.5 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 19.5 12 m 19.5 15.866 16.366 19 12.5 19 c 8.634 19 5.5 15.866 5.5\n" +
		"12 c 5.5 8.134 8.634 5 12.5 5 c 16.366 5 19.5 8.134 19.5 12 c h\n" +
		"19.5 12 m S\n" +
		"8 12 m 16 12 l S\n" +
		"13 9 m 16 12 l 13 15 l S\n"

	annotationTextRightPointerAppearance = "0.9 0.4 0.2 rg\n" +
		"4 M 6 8 m 6 16 l 18 12 l h\n" +
		"f\n"

	annotationTextUpArrowAppearance = "0.2 0.6 0.9 RG 2.5 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 12 6 m 12 18 l S\n" +
		"9 15 m 12 18 l 15 15 l S\n"

	annotationTextUpLeftArrowAppearance = "0.9 0.2 0.8 RG 2.5 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 18 6 m 6 18 l S\n" +
		"6 18 m 11 18 l S\n" +
		"6 18 m 6 13 l S\n"

	annotationTextCrossHairsAppearance = "0.2 0.8 0.3 RG 2.5 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 12 10 m 12 14 l S\n" +
		"10 12 m 14 12 l S\n" +
		"17 12 m 17 9.239 14.761 7 12 7 c 9.239 7 7 9.239 7 12 c 7 14.761 9.239 17 12 17 c 14.761 17 17 14.761 17 12 c h S\n"
)

// Standard Poppler FileAttachment annotation icon appearance streams (Annot.cc:6818-6929).
const (
	annotationFileAttachmentPushPinAppearance = "4.301 23 m 19.699 23 l 21.523 23 23 21.523 23 19.699 c 23 4.301 l 23\n" +
		"2.477 21.523 1 19.699 1 c 4.301 1 l 2.477 1 1 2.477 1 4.301 c 1 19.699\n" +
		"l 1 21.523 2.477 23 4.301 23 c h\n" +
		"4.301 23 m f\n" +
		"0.533333 0.541176 0.521569 RG 2 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 5 4 m 6 5 l S\n" +
		"2 w\n" +
		"11 14 m 9 12 l 6 12 l 13 5 l 13 8 l 15 10 l 18 11 l 20 11 l 12 19 l 12\n" +
		"17 l 11 14 l h\n" +
		"11 14 m S\n" +
		"3 w\n" +
		"6 5 m 9 8 l S\n" +
		"0.729412 0.741176 0.713725 RG 2 w\n" +
		"5 5 m 6 6 l S\n" +
		"2 w\n" +
		"11 15 m 9 13 l 6 13 l 13 6 l 13 9 l 15 11 l 18 12 l 20 12 l 12 20 l 12\n" +
		"18 l 11 15 l h\n" +
		"11 15 m S\n" +
		"3 w\n" +
		"6 6 m 9 9 l S\n"

	annotationFileAttachmentPaperclipAppearance = "4.301 23 m 19.699 23 l 21.523 23 23 21.523 23 19.699 c 23 4.301 l 23\n" +
		"2.477 21.523 1 19.699 1 c 4.301 1 l 2.477 1 1 2.477 1 4.301 c 1 19.699\n" +
		"l 1 21.523 2.477 23 4.301 23 c h\n" +
		"4.301 23 m f\n" +
		"0.533333 0.541176 0.521569 RG 2 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M 16.645 12.035 m 12.418 7.707 l 10.902 6.559 6.402 11.203 8.09 12.562 c\n" +
		"14.133 18.578 l 14.949 19.387 16.867 19.184 17.539 18.465 c 20.551\n" +
		"15.23 l 21.191 14.66 21.336 12.887 20.426 12.102 c 13.18 4.824 l 12.18\n" +
		"3.82 6.25 2.566 4.324 4.461 c 3 6.395 3.383 11.438 4.711 12.801 c 9.648\n" +
		"17.887 l S\n" +
		"0.729412 0.741176 0.713725 RG 16.645 13.035 m 12.418 8.707 l\n" +
		"10.902 7.559 6.402 12.203 8.09 13.562 c\n" +
		"14.133 19.578 l 14.949 20.387 16.867 20.184 17.539 19.465 c 20.551\n" +
		"16.23 l 21.191 15.66 21.336 13.887 20.426 13.102 c 13.18 5.824 l 12.18\n" +
		"4.82 6.25 3.566 4.324 5.461 c 3 7.395 3.383 12.438 4.711 13.801 c 9.648\n" +
		"18.887 l S\n"

	annotationFileAttachmentGraphAppearance = "4.301 23 m 19.699 23 l 21.523 23 23 21.523 23 19.699 c 23 4.301 l 23\n" +
		"2.477 21.523 1 19.699 1 c 4.301 1 l 2.477 1 1 2.477 1 4.301 c 1 19.699\n" +
		"l 1 21.523 2.477 23 4.301 23 c h\n" +
		"4.301 23 m f\n" +
		"0.533333 0.541176 0.521569 RG 1 w\n" +
		"1 J\n" +
		"0 j\n" +
		"[] 0.0 d\n" +
		"4 M 18.5 15.5 m 18.5 13.086 l 16.086 15.5 l 18.5 15.5 l h\n" +
		"18.5 15.5 m S\n" +
		"7 7 m 10 11 l 13 9 l 18 15 l S\n" +
		"0.729412 0.741176 0.713725 RG 7 8 m 10 12 l 13 10 l 18 16 l S\n" +
		"18.5 16.5 m 18.5 14.086 l 16.086 16.5 l 18.5 16.5 l h\n" +
		"18.5 16.5 m S\n" +
		"0.533333 0.541176 0.521569 RG 2 w\n" +
		"1 j\n" +
		"3 19 m 3 3 l 21 3 l S\n" +
		"0.729412 0.741176 0.713725 RG 3 20 m 3 4 l 21 4 l S\n"

	annotationFileAttachmentTagAppearance = "4.301 23 m 19.699 23 l 21.523 23 23 21.523 23 19.699 c 23 4.301 l 23\n" +
		"2.477 21.523 1 19.699 1 c 4.301 1 l 2.477 1 1 2.477 1 4.301 c 1 19.699\n" +
		"l 1 21.523 2.477 23 4.301 23 c h\n" +
		"4.301 23 m f\n" +
		"0.533333 0.541176 0.521569 RG 0.999781 w\n" +
		"1 J\n" +
		"1 j\n" +
		"[] 0.0 d\n" +
		"4 M q 1 0 0 -1 0 24 cm\n" +
		"8.492 8.707 m 8.492 9.535 7.82 10.207 6.992 10.207 c 6.164 10.207 5.492\n" +
		"9.535 5.492 8.707 c 5.492 7.879 6.164 7.207 6.992 7.207 c 7.82 7.207\n" +
		"8.492 7.879 8.492 8.707 c h\n" +
		"8.492 8.707 m S Q\n" +
		"2 w\n" +
		"20.078 11.414 m 20.891 10.602 20.785 9.293 20.078 8.586 c 14.422 2.93 l\n" +
		"13.715 2.223 12.301 2.223 11.594 2.93 c 3.816 10.707 l 3.109 11.414\n" +
		"2.402 17.781 3.816 19.195 c 5.23 20.609 11.594 19.902 12.301 19.195 c\n" +
		"20.078 11.414 l h\n" +
		"20.078 11.414 m S\n" +
		"0.729412 0.741176 0.713725 RG 20.078 12.414 m\n" +
		"20.891 11.605 20.785 10.293 20.078 9.586 c 14.422 3.93 l\n" +
		"13.715 3.223 12.301 3.223 11.594 3.93 c 3.816 11.707 l 3.109 12.414\n" +
		"2.402 18.781 3.816 20.195 c 5.23 21.609 11.594 20.902 12.301 20.195 c\n" +
		"20.078 12.414 l h\n" +
		"20.078 12.414 m S\n" +
		"0.533333 0.541176 0.521569 RG 1 w\n" +
		"0 j\n" +
		"11.949 13.184 m 16.191 8.941 l S\n" +
		"0.729412 0.741176 0.713725 RG 11.949 14.184 m 16.191 9.941 l S\n" +
		"0.533333 0.541176 0.521569 RG 14.07 6.82 m 9.828 11.062 l S\n" +
		"0.729412 0.741176 0.713725 RG 14.07 7.82 m 9.828 12.062 l S\n" +
		"0.533333 0.541176 0.521569 RG 6.93 15.141 m 8 20 14.27 20.5 16 20.5 c\n" +
		"18.094 20.504 19.5 20 19.5 18 c 19.5 16.699 20.91 16.418 22.5 16.5 c S\n" +
		"0.729412 0.741176 0.713725 RG 0.999781 w\n" +
		"1 j\n" +
		"q 1 0 0 -1 0 24 cm\n" +
		"8.492 7.707 m 8.492 8.535 7.82 9.207 6.992 9.207 c 6.164 9.207 5.492\n" +
		"8.535 5.492 7.707 c 5.492 6.879 6.164 6.207 6.992 6.207 c 7.82 6.207\n" +
		"8.492 6.879 8.492 7.707 c h\n" +
		"8.492 7.707 m S Q\n" +
		"1 w\n" +
		"0 j\n" +
		"6.93 16.141 m 8 21 14.27 21.5 16 21.5 c 18.094 21.504 19.5 21 19.5 19 c\n" +
		"19.5 17.699 20.91 17.418 22.5 17.5 c S\n"
)

func annotationTextIconAppearance(icon string) string {
	switch icon {
	case "", "Note":
		return annotationTextNoteAppearance
	case "Comment":
		return annotationTextCommentAppearance
	case "Key":
		return annotationTextKeyAppearance
	case "Help":
		return annotationTextHelpAppearance
	case "NewParagraph":
		return annotationTextNewParagraphAppearance
	case "Paragraph":
		return annotationTextParagraphAppearance
	case "Insert":
		return annotationTextInsertAppearance
	case "Cross":
		return annotationTextCrossAppearance
	case "Circle":
		return annotationTextCircleAppearance
	case "Check":
		return annotationTextCheckAppearance
	case "Star":
		return annotationTextStarAppearance
	case "RightArrow":
		return annotationTextRightArrowAppearance
	case "RightPointer":
		return annotationTextRightPointerAppearance
	case "UpArrow":
		return annotationTextUpArrowAppearance
	case "UpLeftArrow":
		return annotationTextUpLeftArrowAppearance
	case "CrossHairs":
		return annotationTextCrossHairsAppearance
	default:
		return ""
	}
}

func annotationFileAttachmentIconAppearance(icon string) string {
	switch icon {
	case "", "PushPin":
		return annotationFileAttachmentPushPinAppearance
	case "Paperclip":
		return annotationFileAttachmentPaperclipAppearance
	case "Graph":
		return annotationFileAttachmentGraphAppearance
	case "Tag":
		return annotationFileAttachmentTagAppearance
	default:
		return ""
	}
}

// annotationAppearanceBBox mirrors Poppler AnnotAppearanceBBox (Annot.cc:1211-1261).
type annotationAppearanceBBox struct {
	origX       float64
	origY       float64
	borderWidth float64
	minX        float64
	minY        float64
	maxX        float64
	maxY        float64
}

func newAnnotationAppearanceBBox(rect [4]float64) *annotationAppearanceBBox {
	return &annotationAppearanceBBox{
		origX: rect[0],
		origY: rect[1],
		minX:  0,
		minY:  0,
		maxX:  rect[2] - rect[0],
		maxY:  rect[3] - rect[1],
	}
}

func (b *annotationAppearanceBBox) extendTo(x, y float64) {
	if x < b.minX {
		b.minX = x
	} else if x > b.maxX {
		b.maxX = x
	}
	if y < b.minY {
		b.minY = y
	} else if y > b.maxY {
		b.maxY = y
	}
}

func (b *annotationAppearanceBBox) setBorderWidth(w float64) {
	b.borderWidth = w
}

func (b *annotationAppearanceBBox) bboxRect() [4]float64 {
	return [4]float64{
		b.minX - b.borderWidth,
		b.minY - b.borderWidth,
		b.maxX + b.borderWidth,
		b.maxY + b.borderWidth,
	}
}

func (b *annotationAppearanceBBox) pageRect() [4]float64 {
	return [4]float64{
		b.origX + b.minX - b.borderWidth,
		b.origY + b.minY - b.borderWidth,
		b.origX + b.maxX + b.borderWidth,
		b.origY + b.maxY + b.borderWidth,
	}
}

type annotationBorderStyle int

const (
	annotBorderSolid annotationBorderStyle = iota
	annotBorderDashed
	annotBorderBeveled
	annotBorderInset
	annotBorderUnderlined
)

type annotationBorderSpec struct {
	width float64
	style annotationBorderStyle
	dash  []float64
}

// annotationParseBorder mirrors Poppler AnnotBorderBS / AnnotBorderArray (Annot.cc:558-678).
func annotationParseBorder(dict *entity.Dict, defaultWidth float64) annotationBorderSpec {
	spec := annotationBorderSpec{
		width: defaultWidth,
		style: annotBorderSolid,
	}
	if dict == nil {
		return spec
	}
	if bs, ok := dict.Get(entity.Name("BS")).(*entity.Dict); ok {
		spec.width = 1.0
		if w, ok := annotationNumber(bs.Get(entity.Name("W"))); ok && w >= 0 {
			spec.width = w
		}
		switch annotationName(bs.Get(entity.Name("S"))) {
		case "D":
			spec.style = annotBorderDashed
			if dash, ok := annotationNumberArray(bs.Get(entity.Name("D"))); ok && len(dash) > 0 {
				spec.dash = dash
			} else {
				spec.dash = []float64{3}
			}
		case "B":
			spec.style = annotBorderBeveled
		case "I":
			spec.style = annotBorderInset
		case "U":
			spec.style = annotBorderUnderlined
		default:
			spec.style = annotBorderSolid
		}
		return spec
	}
	if arr, ok := dict.Get(entity.Name("Border")).(*entity.Array); ok && arr.Len() >= 3 {
		if w, ok := annotationNumber(arr.Get(2)); ok && w >= 0 {
			spec.width = w
		}
		if arr.Len() >= 4 {
			if dash, ok := annotationNumberArray(arr.Get(3)); ok && len(dash) > 0 {
				spec.style = annotBorderDashed
				spec.dash = dash
			}
		}
	}
	return spec
}

// annotationAppendLineStyleForBorder mirrors AnnotAppearanceBuilder::setLineStyleForBorder (Annot.cc:1711-1726).
func annotationAppendLineStyleForBorder(b *strings.Builder, border annotationBorderSpec) {
	if border.style == annotBorderDashed && len(border.dash) > 0 {
		b.WriteByte('[')
		for _, d := range border.dash {
			fmt.Fprintf(b, " %.2f", d)
		}
		b.WriteString(" ] 0 d\n")
	} else {
		b.WriteString("[] 0 d\n")
	}
	fmt.Fprintf(b, "%.2f w\n", border.width)
}

// annotationAppendDrawColor mirrors AnnotAppearanceBuilder::setDrawColor (Annot.cc:1684-1702).
func annotationAppendDrawColor(b *strings.Builder, values []float64, fill bool) {
	switch len(values) {
	case 1:
		op := 'G'
		if fill {
			op = 'g'
		}
		fmt.Fprintf(b, "%.5f %c\n", values[0], op)
	case 3:
		op := "RG"
		if fill {
			op = "rg"
		}
		fmt.Fprintf(b, "%.5f %.5f %.5f %s\n", values[0], values[1], values[2], op)
	case 4:
		op := 'K'
		if fill {
			op = 'k'
		}
		fmt.Fprintf(b, "%.5f %.5f %.5f %.5f %c\n", values[0], values[1], values[2], values[3], op)
	}
}

func annotationOpacity(dict *entity.Dict) float64 {
	if dict == nil {
		return 1.0
	}
	if ca, ok := annotationNumber(dict.Get(entity.Name("CA"))); ok {
		return ca
	}
	return 1.0
}

// annotationCreateForm mirrors Poppler Annot::createForm (Annot.cc:1947-1971).
func annotationCreateForm(content string, bbox [4]float64, transparencyGroup bool, resources *entity.Dict) *entity.Stream {
	data := []byte(content)
	dict := entity.NewDict()
	dict.Set(entity.Name("Type"), entity.Name("XObject"))
	dict.Set(entity.Name("Subtype"), entity.Name("Form"))
	dict.Set(entity.Name("FormType"), entity.NewInteger(1))
	dict.Set(entity.Name("BBox"), entity.NewArray(
		entity.NewReal(bbox[0]),
		entity.NewReal(bbox[1]),
		entity.NewReal(bbox[2]),
		entity.NewReal(bbox[3]),
	))
	if transparencyGroup {
		groupDict := entity.NewDict()
		groupDict.Set(entity.Name("S"), entity.Name("Transparency"))
		dict.Set(entity.Name("Group"), groupDict)
	}
	if resources != nil {
		dict.Set(entity.Name("Resources"), resources)
	} else {
		dict.Set(entity.Name("Resources"), entity.NewDict())
	}
	dict.Set(entity.Name("Length"), entity.NewInteger(int64(len(data))))
	return entity.NewStream(dict, data)
}

// annotationCreateResourcesDict mirrors Poppler Annot::createResourcesDict (Annot.cc:1973-1993).
func annotationCreateResourcesDict(formName string, formStream *entity.Stream, stateName string, opacity float64, blendMode string) *entity.Dict {
	gsDict := entity.NewDict()
	if opacity != 1 {
		gsDict.Set(entity.Name("CA"), entity.NewReal(opacity))
		gsDict.Set(entity.Name("ca"), entity.NewReal(opacity))
	}
	if blendMode != "" {
		gsDict.Set(entity.Name("BM"), entity.Name(blendMode))
	}
	stateDict := entity.NewDict()
	stateDict.Set(entity.Name(stateName), gsDict)

	formDict := entity.NewDict()
	formDict.Set(entity.Name(formName), formStream)

	resDict := entity.NewDict()
	resDict.Set(entity.Name("ExtGState"), stateDict)
	resDict.Set(entity.Name("XObject"), formDict)
	return resDict
}

// annotationBuildWrappedForm wraps an appearance content buffer in a Form XObject,
// matching Poppler's opacity and blend-mode transparency group nesting (Annot.cc).
func annotationBuildWrappedForm(content string, bbox [4]float64, opacity float64, blendMode string) *entity.Stream {
	if blendMode == "" {
		if opacity == 1 {
			return annotationCreateForm(content, bbox, false, nil)
		}
		inner := annotationCreateForm(content, bbox, true, nil)
		res := annotationCreateResourcesDict("Fm0", inner, "GS0", opacity, "")
		return annotationCreateForm("/GS0 gs\n/Fm0 Do", bbox, false, res)
	}
	inner := annotationCreateForm(content, bbox, true, nil)
	res := annotationCreateResourcesDict("Fm0", inner, "GS0", 1, blendMode)
	if opacity == 1 {
		return annotationCreateForm("/GS0 gs\n/Fm0 Do", bbox, false, res)
	}
	mid := annotationCreateForm("/GS0 gs\n/Fm0 Do", bbox, true, res)
	res2 := annotationCreateResourcesDict("Fm0", mid, "GS0", opacity, "")
	return annotationCreateForm("/GS0 gs\n/Fm0 Do", bbox, false, res2)
}

// annotationLineEndingXShorten mirrors AnnotAppearanceBuilder::lineEndingXShorten (Annot.cc:1914-1926).
func annotationLineEndingXShorten(style string, size float64) float64 {
	switch style {
	case "Circle", "ClosedArrow", "Diamond", "Square":
		return size
	default:
		return 0
	}
}

// annotationLineEndingXExtendBBox mirrors AnnotAppearanceBuilder::lineEndingXExtendBBox (Annot.cc:1928-1940).
func annotationLineEndingXExtendBBox(style string, size float64) float64 {
	switch style {
	case "RClosedArrow", "ROpenArrow":
		return size
	case "Slash":
		return math.Cos(math.Pi/3.0) * size / 2.0
	default:
		return 0
	}
}

// annotationDrawLineEnding mirrors AnnotAppearanceBuilder::drawLineEnding (Annot.cc:1785-1912).
func annotationDrawLineEnding(b *strings.Builder, style string, x, y, size float64, fill bool, m [6]float64) {
	closeOp := "s\n"
	if fill {
		closeOp = "b\n"
	}
	switch style {
	case "Square":
		half := size / 2.0
		xs := [3]float64{x - size, x - size, x}
		ys := [3]float64{y + half, y - half, y - half}
		tx, ty := transformAnnotationPoint(m, x, y+half)
		fmt.Fprintf(b, "%.2f %.2f m\n", tx, ty)
		for i := 0; i < 3; i++ {
			tx, ty = transformAnnotationPoint(m, xs[i], ys[i])
			fmt.Fprintf(b, "%.2f %.2f l\n", tx, ty)
		}
		b.WriteString(closeOp)
	case "Circle":
		half := size / 2.0
		bc := annotationBezierCircle * half
		x1 := [4]float64{x, x - half - bc, x - size, x - half + bc}
		x2 := [4]float64{x - half + bc, x - size, x - half - bc, x}
		x3 := [4]float64{x - half, x - size, x - half, x}
		y1 := [4]float64{y + bc, y + half, y - bc, y - half}
		y2 := [4]float64{y + half, y + bc, y - half, y - bc}
		y3 := [4]float64{y + half, y, y - half, y}
		tx, ty := transformAnnotationPoint(m, x, y)
		fmt.Fprintf(b, "%.2f %.2f m\n", tx, ty)
		for i := 0; i < 4; i++ {
			tx0, ty0 := transformAnnotationPoint(m, x1[i], y1[i])
			tx1, ty1 := transformAnnotationPoint(m, x2[i], y2[i])
			tx2, ty2 := transformAnnotationPoint(m, x3[i], y3[i])
			fmt.Fprintf(b, "%.2f %.2f %.2f %.2f %.2f %.2f c\n", tx0, ty0, tx1, ty1, tx2, ty2)
		}
		b.WriteString(closeOp)
	case "Diamond":
		half := size / 2.0
		xs := [3]float64{x - half, x - size, x - half}
		ys := [3]float64{y + half, y, y - half}
		tx, ty := transformAnnotationPoint(m, x, y)
		fmt.Fprintf(b, "%.2f %.2f m\n", tx, ty)
		for i := 0; i < 3; i++ {
			tx, ty = transformAnnotationPoint(m, xs[i], ys[i])
			fmt.Fprintf(b, "%.2f %.2f l\n", tx, ty)
		}
		b.WriteString(closeOp)
	case "OpenArrow", "ClosedArrow", "ROpenArrow", "RClosedArrow":
		orient := 1.0
		if style == "ROpenArrow" || style == "RClosedArrow" {
			orient = -1.0
		}
		isOpen := style == "OpenArrow" || style == "ROpenArrow"
		xOffs := orient * size
		yOffs := math.Tan(math.Pi/6.0) * size
		tx, ty := transformAnnotationPoint(m, x-xOffs, y+yOffs)
		fmt.Fprintf(b, "%.2f %.2f m\n", tx, ty)
		tx, ty = transformAnnotationPoint(m, x, y)
		fmt.Fprintf(b, "%.2f %.2f l\n", tx, ty)
		tx, ty = transformAnnotationPoint(m, x-xOffs, y-yOffs)
		fmt.Fprintf(b, "%.2f %.2f l\n", tx, ty)
		if isOpen {
			b.WriteString("S\n")
		} else {
			b.WriteString(closeOp)
		}
	case "Butt":
		half := size / 2.0
		tx, ty := transformAnnotationPoint(m, x, y+half)
		fmt.Fprintf(b, "%.2f %.2f m\n", tx, ty)
		tx, ty = transformAnnotationPoint(m, x, y-half)
		fmt.Fprintf(b, "%.2f %.2f l S\n", tx, ty)
	case "Slash":
		half := size / 2.0
		xOffs := math.Cos(math.Pi/3.0) * half
		tx, ty := transformAnnotationPoint(m, x-xOffs, y-half)
		fmt.Fprintf(b, "%.2f %.2f m\n", tx, ty)
		tx, ty = transformAnnotationPoint(m, x+xOffs, y+half)
		fmt.Fprintf(b, "%.2f %.2f l\nS\n", tx, ty)
	}
}
